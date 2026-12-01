package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/lk/zoek/backend/internal/logger"
	"github.com/lk/zoek/backend/internal/middleware"
	"github.com/lk/zoek/backend/internal/model"
	"github.com/lk/zoek/backend/internal/store"
	"github.com/lk/zoek/backend/internal/ws"
	"github.com/lk/zoek/backend/pkg/wechat"
	"gorm.io/driver/sqlite" // test-only: in-memory SQLite for fast tests
	"gorm.io/gorm"
)

// qrEnvVersionSeen 记录 mock 小程序码接口最近一次收到的 env_version。
// 仅测试用（本包测试不并行）—— 用于断言 env_version 有没有正确透传给微信。
var qrEnvVersionSeen string

// testSetup creates a fully wired test environment with an in-memory SQLite DB.
// Note: production uses MySQL exclusively; SQLite is test-only for speed.
func testSetup(t *testing.T) (*gin.Engine, *middleware.JWTManager, *store.Store) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	s := store.New(db, logger.NewNop())
	if err := s.AutoMigrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	jwt := middleware.NewJWTManager("test-secret", 0)
	r := gin.New()
	r.Use(middleware.RequestID())
	r.Use(middleware.ErrorHandler(logger.NewNop()))

	authH := NewAuthHandler(s, jwt, wechat.NewMockClient(func(code string) (string, string, error) {
		return "wx_openid_" + code, "", nil
	}))
	gameH := NewGameHandler(s, jwt, wechat.NewMockQRClient(
		func(code string) (string, string, error) { return "wx_openid_" + code, "", nil },
		func(page, scene, envVersion string) ([]byte, error) {
			qrEnvVersionSeen = envVersion
			return []byte("mock-png-data"), nil
		},
	))
	roundH := NewRoundHandler(s)
	adjH := NewAdjustmentHandler(s)
	swapH := NewSwapHandler(s)
	settleH := NewSettlementHandler(s)
	lbH := NewLeaderboardHandler(s)

	v1 := r.Group("/api/v1")
	{
		v1.POST("/auth/login", authH.Login)
		auth := v1.Group("")
		auth.Use(jwt.Auth())
		{
			auth.GET("/user/profile", authH.GetProfile)
			auth.PUT("/user/profile", authH.UpdateProfile)
			auth.GET("/user/badges", lbH.GetUserBadges)

			auth.POST("/games", gameH.CreateGame)
			auth.GET("/games/active", gameH.GetActiveGames)
			auth.GET("/games/history", gameH.GetHistoryGames)
			auth.GET("/games/:game_id", gameH.GetGame)
			auth.POST("/games/join", gameH.JoinGame)
			auth.POST("/games/:game_id/start", gameH.StartGame)
			auth.POST("/games/:game_id/cancel", gameH.CancelGame)
			auth.POST("/games/:game_id/end", gameH.EndGame)
			auth.GET("/games/:game_id/qrcode", gameH.GetGameQRCode)
			auth.POST("/games/:game_id/hide", gameH.HideGame)
			auth.POST("/games/:game_id/swap_seat", gameH.SwapSeat)
			auth.POST("/games/:game_id/leave", gameH.LeaveGame)
			auth.POST("/games/:game_id/kick", gameH.KickPlayer)
			auth.POST("/games/:game_id/swap_requests", swapH.CreateSwapRequest)
			auth.GET("/games/:game_id/swap_requests/pending", swapH.GetPendingSwapRequest)
			auth.POST("/games/:game_id/swap_requests/:id/:action", swapH.ResolveSwapRequest)
			auth.GET("/rank/me", NewRankHandler(s).GetMyRank)

			// 席位互动道具
			propH := NewPropHandler(s)
			auth.POST("/games/:game_id/props", propH.CreateProp)
			auth.GET("/games/:game_id/props", propH.ListProps)

			auth.POST("/games/:game_id/rounds", roundH.CreateNextRound)
			auth.GET("/games/:game_id/rounds/current", roundH.GetCurrentRound)
			auth.PUT("/games/:game_id/rounds/:round_id/submission", roundH.SubmitScore)
			auth.POST("/games/:game_id/rounds/:round_id/lock", roundH.LockRound)
			auth.POST("/games/:game_id/rounds/:round_id/next", roundH.CreateNextRound)
			auth.GET("/games/:game_id/rounds/:round_id", roundH.GetRoundDetail)
			auth.POST("/games/:game_id/rounds/ding_lock", roundH.DingLockRound)

			auth.POST("/games/:game_id/rounds/:round_id/adjustments", adjH.CreateAdjustment)
			auth.GET("/games/:game_id/adjustments", adjH.ListAdjustments)
			auth.POST("/games/:game_id/adjustments/:adjustment_id/revoke", adjH.RevokeAdjustment)
			auth.GET("/adjustments/config", adjH.GetAdjustmentConfig)

			auth.GET("/games/:game_id/settlement", settleH.GetSettlement)
			auth.GET("/games/:game_id/history", settleH.GetHistoryDetail)

			auth.GET("/leaderboard", lbH.GetLeaderboard)
			auth.GET("/user/stats", lbH.GetUserStats)
		}
	}
	return r, jwt, s
}

// loginAndAuth creates a user via login, returns the auth header.
func loginAndAuth(t *testing.T, r *gin.Engine, code string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"code": code, "nickname": "玩家" + code})
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	token := resp["token"].(string)
	return "Bearer " + token
}

func doRequest(t *testing.T, r *gin.Engine, method, path, auth string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func assertStatus(t *testing.T, w *httptest.ResponseRecorder, expected int) {
	t.Helper()
	if w.Code != expected {
		t.Fatalf("status = %d, want %d, body: %s", w.Code, expected, w.Body.String())
	}
}

func parseJSON(t *testing.T, w *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("parse json: %v, body: %s", err, w.Body.String())
	}
	return m
}

// ---------------------------------------------------------------------------
// Auth tests
// ---------------------------------------------------------------------------

func TestLogin(t *testing.T) {
	r, _, _ := testSetup(t)

	auth := loginAndAuth(t, r, "u1")
	if auth == "" {
		t.Fatal("empty token")
	}

	// Get profile
	w := doRequest(t, r, "GET", "/api/v1/user/profile", auth, nil)
	assertStatus(t, w, http.StatusOK)
	m := parseJSON(t, w)
	if m["nickname"] != "玩家u1" {
		t.Fatalf("nickname = %v, want 玩家u1", m["nickname"])
	}
}

func TestLoginDuplicate(t *testing.T) {
	r, _, _ := testSetup(t)
	auth1 := loginAndAuth(t, r, "dup")
	auth2 := loginAndAuth(t, r, "dup")
	if auth1 == "" || auth2 == "" {
		t.Fatal("empty token")
	}

	// Both should get the same user ID
	w1 := doRequest(t, r, "GET", "/api/v1/user/profile", auth1, nil)
	m1 := parseJSON(t, w1)
	w2 := doRequest(t, r, "GET", "/api/v1/user/profile", auth2, nil)
	m2 := parseJSON(t, w2)
	if m1["user_id"] != m2["user_id"] {
		t.Fatalf("same openid should return same user_id: %v vs %v", m1["user_id"], m2["user_id"])
	}
}

// TestProfilePersistence verifies that a user who saved nickname and avatar
// does NOT get need_profile=true on the next login (PRD §4.2-A 完善资料只弹一次).
func TestProfilePersistence(t *testing.T) {
	r, _, _ := testSetup(t)

	loginBody := map[string]string{"code": "prof"}

	// First login: fresh user needs profile
	w := doRequest(t, r, "POST", "/api/v1/auth/login", "", loginBody)
	assertStatus(t, w, http.StatusOK)
	m := parseJSON(t, w)
	if m["need_profile"] != true {
		t.Fatalf("fresh user need_profile = %v, want true", m["need_profile"])
	}
	if m["avatar_url"] != "" {
		t.Fatalf("fresh user avatar_url = %v, want empty", m["avatar_url"])
	}
	token := "Bearer " + m["token"].(string)

	// Save profile (nickname + relative-path avatar)
	w = doRequest(t, r, "PUT", "/api/v1/user/profile", token,
		map[string]string{"nickname": "阿强", "avatar_url": "/uploads/avatars/test_avatar.jpg"})
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	if m["need_profile"] != false {
		t.Fatalf("after save need_profile = %v, want false", m["need_profile"])
	}

	// Re-login: profile must be complete, no need to fill again
	w = doRequest(t, r, "POST", "/api/v1/auth/login", "", loginBody)
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	if m["need_profile"] != false {
		t.Fatalf("re-login need_profile = %v, want false", m["need_profile"])
	}
	if m["nickname"] != "阿强" {
		t.Fatalf("re-login nickname = %v, want 阿强", m["nickname"])
	}
	if m["avatar_url"] != "/uploads/avatars/test_avatar.jpg" {
		t.Fatalf("re-login avatar_url = %v, want /uploads/avatars/test_avatar.jpg", m["avatar_url"])
	}
}

// TestProfileEmptyAvatarNotComplete verifies that saving only a nickname
// (without avatar) still leaves need_profile=true.
func TestProfileEmptyAvatarNotComplete(t *testing.T) {
	r, _, _ := testSetup(t)

	w := doRequest(t, r, "POST", "/api/v1/auth/login", "", map[string]string{"code": "noav"})
	assertStatus(t, w, http.StatusOK)
	m := parseJSON(t, w)
	token := "Bearer " + m["token"].(string)

	// Save nickname only (no avatar)
	w = doRequest(t, r, "PUT", "/api/v1/user/profile", token,
		map[string]string{"nickname": "阿明", "avatar_url": ""})
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	if m["need_profile"] != true {
		t.Fatalf("after saving nickname only need_profile = %v, want true", m["need_profile"])
	}

	// Re-login: profile still incomplete
	w = doRequest(t, r, "POST", "/api/v1/auth/login", "", map[string]string{"code": "noav"})
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	if m["need_profile"] != true {
		t.Fatalf("re-login without avatar need_profile = %v, want true", m["need_profile"])
	}
}

// ---------------------------------------------------------------------------
// Game lifecycle tests
// ---------------------------------------------------------------------------

// createGameAndStart creates a game, has a second user join, and starts it.
func createGameAndStart(t *testing.T, r *gin.Engine) (int64, string, string) {
	t.Helper()
	auth1 := loginAndAuth(t, r, "creator")
	auth2 := loginAndAuth(t, r, "joiner")

	// Create game
	w := doRequest(t, r, "POST", "/api/v1/games", auth1, map[string]string{"name": "今晚麻将", "request_id": "r1"})
	assertStatus(t, w, http.StatusCreated)
	m := parseJSON(t, w)
	gameID := int64(m["game_id"].(float64))
	token := m["invite_token"].(string)

	// Join
	w = doRequest(t, r, "POST", "/api/v1/games/join", auth2, map[string]string{"invite_token": token, "request_id": "r2"})
	assertStatus(t, w, http.StatusCreated)

	// Start
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/start", gameID), auth1, map[string]string{"request_id": "r3"})
	assertStatus(t, w, http.StatusOK)

	return gameID, auth1, auth2
}

// TestPropEvents 道具事件：发送→轮询拉取；非法类型拒绝；since_id 增量拉取。
func TestPropEvents(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auth1, auth2 := createGameAndStart(t, r)

	// 双方各自的 player_id：creator=owner 角色，joiner=player
	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	var p1, p2 float64
	for _, p := range parseJSON(t, w)["players"].([]interface{}) {
		pm := p.(map[string]interface{})
		if pm["role"].(string) == "owner" {
			p1 = pm["player_id"].(float64)
		} else {
			p2 = pm["player_id"].(float64)
		}
	}

	// 非法类型 → 400
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/props", gameID), auth1,
		map[string]interface{}{"to_player_id": p2, "type": "nuke"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid type: status = %d, want 400", w.Code)
	}

	// 正常发送（kick 台下猛踢）
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/props", gameID), auth1,
		map[string]interface{}{"to_player_id": p2, "type": "kick"})
	assertStatus(t, w, http.StatusCreated)
	evID := int64(parseJSON(t, w)["id"].(float64))
	if evID <= 0 {
		t.Fatalf("event id = %v", parseJSON(t, w)["id"])
	}

	// 花儿谢了
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/props", gameID), auth2,
		map[string]interface{}{"to_player_id": p1, "type": "flower"})
	assertStatus(t, w, http.StatusCreated)

	// joiner 增量拉取 since 0 → 2 条
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/props?since_id=0", gameID), auth2, nil)
	assertStatus(t, w, http.StatusOK)
	props := parseJSON(t, w)["props"].([]interface{})
	if len(props) != 2 {
		t.Fatalf("props len = %d, want 2", len(props))
	}
	if props[0].(map[string]interface{})["type"].(string) != "kick" {
		t.Fatalf("first prop type = %v, want kick", props[0])
	}

	// since_id=evID → 只剩 flower 1 条
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/props?since_id=%d", gameID, evID), auth2, nil)
	assertStatus(t, w, http.StatusOK)
	props = parseJSON(t, w)["props"].([]interface{})
	if len(props) != 1 || props[0].(map[string]interface{})["type"].(string) != "flower" {
		t.Fatalf("since_id incremental props = %v", props)
	}
}

func TestCreateGame(t *testing.T) {
	r, _, _ := testSetup(t)
	auth := loginAndAuth(t, r, "creator")

	w := doRequest(t, r, "POST", "/api/v1/games", auth, map[string]string{"name": "测试牌局", "request_id": "r1"})
	assertStatus(t, w, http.StatusCreated)
	m := parseJSON(t, w)
	if m["name"] != "测试牌局" {
		t.Fatalf("name = %v", m["name"])
	}
	if m["status"] != "forming" {
		t.Fatalf("status = %v", m["status"])
	}
	if m["invite_token"] == "" || m["invite_token"] == nil {
		t.Fatal("missing invite_token")
	}
}

func TestCreateGameDefaultName(t *testing.T) {
	r, _, _ := testSetup(t)
	auth := loginAndAuth(t, r, "creator")

	w := doRequest(t, r, "POST", "/api/v1/games", auth, map[string]string{"request_id": "r1"})
	assertStatus(t, w, http.StatusCreated)
	m := parseJSON(t, w)
	// 开台零摩擦：不填台名时自动生成「M月D日」，标题里不带固定的「得闲开台」前缀
	now := time.Now()
	want := strconv.Itoa(int(now.Month())) + "月" + strconv.Itoa(now.Day()) + "日"
	if m["name"] != want {
		t.Fatalf("name = %v, want %v", m["name"], want)
	}
}

func TestJoinGameAlreadyJoined(t *testing.T) {
	r, _, _ := testSetup(t)
	auth := loginAndAuth(t, r, "creator")

	w := doRequest(t, r, "POST", "/api/v1/games", auth, map[string]string{"request_id": "r1"})
	m := parseJSON(t, w)
	token := m["invite_token"].(string)

	// Creator tries to join again
	w = doRequest(t, r, "POST", "/api/v1/games/join", auth, map[string]string{"invite_token": token, "request_id": "r2"})
	assertStatus(t, w, http.StatusOK)
}

// 已完结的台：邀请/扫码入口不再进房。
//
//	在台雀友（含曾离座）返回 GAME_ENDED + game_id，前端跳对局记录详情；
//	非本台玩家按已散台提示（GAME_DISSOLVED），不跳转也不外泄 game_id。
func TestJoinEndedGameReturnsDetailHint(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auths := createGame4P(t, r)

	// 打完一局并散台
	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auths[0], nil)
	assertStatus(t, w, http.StatusOK)
	roundID := int64(parseJSON(t, w)["round_id"].(float64))
	playRound(t, r, gameID, roundID, auths, []int{10, 5, -5, -10})
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auths[0], map[string]string{"request_id": "e1"})
	assertStatus(t, w, http.StatusOK)

	token := strconv.FormatInt(gameID, 10)

	// 台内雀友再点旧邀请：即便当年在座也拿 GAME_ENDED（不能再进房）
	w = doRequest(t, r, "POST", "/api/v1/games/join", auths[1],
		map[string]interface{}{"invite_token": token, "request_id": "rejoin-ended"})
	assertStatus(t, w, http.StatusBadRequest)
	m := parseJSON(t, w)
	if m["code"] != "GAME_ENDED" {
		t.Fatalf("join ended game code = %v, want GAME_ENDED", m["code"])
	}
	if int64(m["game_id"].(float64)) != gameID {
		t.Fatalf("join ended game game_id = %v, want %d", m["game_id"], gameID)
	}

	// 局外人点旧邀请：非本台玩家按已散台提示，不带 game_id（记录仅同台可见）
	outside := loginAndAuth(t, r, "outsider")
	w = doRequest(t, r, "POST", "/api/v1/games/join", outside,
		map[string]interface{}{"invite_token": token, "request_id": "join-ended"})
	assertStatus(t, w, http.StatusBadRequest)
	if m = parseJSON(t, w); m["code"] != "GAME_DISSOLVED" {
		t.Fatalf("outsider join ended game code = %v, want GAME_DISSOLVED", m["code"])
	}
	if _, has := m["game_id"]; has {
		t.Fatalf("outsider join ended game should not leak game_id, got %v", m["game_id"])
	}
}

// 散台后一律拦截给分：牌局结束积分已结算，不再接受任何转分
// （给分早已一律直接生效，「发起→确认」那套补退分流程已下线）。
func TestAdjustmentRejectedAfterEnd(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auths := createGame4P(t, r)

	// 打完一局并散台
	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auths[0], nil)
	assertStatus(t, w, http.StatusOK)
	roundID := int64(parseJSON(t, w)["round_id"].(float64))
	playRound(t, r, gameID, roundID, auths, []int{10, 5, -5, -10})
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auths[0], map[string]string{"request_id": "e1"})
	assertStatus(t, w, http.StatusOK)

	// 拿一个在座玩家的 player_id 作为转分目标
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auths[0], nil)
	assertStatus(t, w, http.StatusOK)
	players := parseJSON(t, w)["players"].([]interface{})
	toID := int64(players[1].(map[string]interface{})["player_id"].(float64))

	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/0/adjustments", gameID), auths[0],
		map[string]interface{}{
			"to_player_id":    toID,
			"adjustment_type": "supplement",
			"amount":          5,
			"request_id":      "adj-after-end",
		})
	assertStatus(t, w, http.StatusBadRequest)
	if m := parseJSON(t, w); m["code"] != "GAME_ENDED" {
		t.Fatalf("散台后给分 code = %v, want GAME_ENDED", m["code"])
	}
}

func TestSwapSeat(t *testing.T) {
	r, _, _ := testSetup(t)
	creator := loginAndAuth(t, r, "creator")
	joiner := loginAndAuth(t, r, "joiner")

	w := doRequest(t, r, "POST", "/api/v1/games", creator, map[string]string{"request_id": "r1"})
	assertStatus(t, w, http.StatusCreated)
	inviteToken := parseJSON(t, w)["invite_token"].(string)

	// 第二位玩家加入（凑满 2 人自动开局）
	w = doRequest(t, r, "POST", "/api/v1/games/join", joiner, map[string]string{"invite_token": inviteToken, "request_id": "r2"})
	assertStatus(t, w, http.StatusCreated)
	gameID := int64(parseJSON(t, w)["game_id"].(float64))

	// joiner 在 2 号位，长按换到空位 4：立即生效，无需申请
	path := fmt.Sprintf("/api/v1/games/%d/swap_seat", gameID)
	w = doRequest(t, r, "POST", path, joiner, map[string]int{"target_seat": 4})
	assertStatus(t, w, http.StatusOK)
	if m := parseJSON(t, w); m["seat"].(float64) != 4 {
		t.Fatalf("seat = %v, want 4", m["seat"])
	}

	// 换到已占用的 1 号位：需要对方同意，接口直接拒绝
	w = doRequest(t, r, "POST", path, joiner, map[string]int{"target_seat": 1})
	assertStatus(t, w, http.StatusBadRequest)
	if m := parseJSON(t, w); m["code"] != "SEAT_OCCUPIED" {
		t.Fatalf("code = %v, want SEAT_OCCUPIED", m["code"])
	}

	// 非法座位号
	w = doRequest(t, r, "POST", path, joiner, map[string]int{"target_seat": 5})
	assertStatus(t, w, http.StatusBadRequest)

	// 换位后玩家列表按座位号排列：1 号位 creator 在前，4 号位 joiner 在后
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), joiner, nil)
	assertStatus(t, w, http.StatusOK)
	players := parseJSON(t, w)["players"].([]interface{})
	if len(players) != 2 {
		t.Fatalf("players = %d, want 2", len(players))
	}
	if first := players[0].(map[string]interface{}); first["nickname"] != "玩家creator" {
		t.Fatalf("first player = %v, want 玩家creator", first["nickname"])
	}
}

// TestSeatSwapRequest 覆盖「长按他人座位 → 申请 → 对方待处理 → 同意 → 座位互换」。
func TestSeatSwapRequest(t *testing.T) {
	r, _, _ := testSetup(t)
	creator := loginAndAuth(t, r, "creator")
	joiner := loginAndAuth(t, r, "joiner")

	w := doRequest(t, r, "POST", "/api/v1/games", creator, map[string]string{"request_id": "r1"})
	assertStatus(t, w, http.StatusCreated)
	inviteToken := parseJSON(t, w)["invite_token"].(string)
	w = doRequest(t, r, "POST", "/api/v1/games/join", joiner, map[string]string{"invite_token": inviteToken, "request_id": "r2"})
	assertStatus(t, w, http.StatusCreated)
	gameID := int64(parseJSON(t, w)["game_id"].(float64))

	// joiner（2位）申请与 creator（1位）互换
	base := fmt.Sprintf("/api/v1/games/%d/swap_requests", gameID)
	w = doRequest(t, r, "POST", base, joiner, map[string]int{"target_seat": 1})
	assertStatus(t, w, http.StatusCreated)
	reqID := int64(parseJSON(t, w)["request"].(map[string]interface{})["id"].(float64))

	// 重复申请应被拒
	w = doRequest(t, r, "POST", base, joiner, map[string]int{"target_seat": 1})
	assertStatus(t, w, http.StatusBadRequest)
	if m := parseJSON(t, w); m["code"] != "SWAP_PENDING" {
		t.Fatalf("code = %v, want SWAP_PENDING", m["code"])
	}

	// 目标座位为空：提示直接换座
	w = doRequest(t, r, "POST", base, joiner, map[string]int{"target_seat": 3})
	assertStatus(t, w, http.StatusBadRequest)
	if m := parseJSON(t, w); m["code"] != "SEAT_EMPTY" {
		t.Fatalf("code = %v, want SEAT_EMPTY", m["code"])
	}

	// 接收方（creator）轮询到待处理申请
	w = doRequest(t, r, "GET", base+"/pending", creator, nil)
	assertStatus(t, w, http.StatusOK)
	pending := parseJSON(t, w)["request"].(map[string]interface{})
	if int64(pending["id"].(float64)) != reqID {
		t.Fatalf("pending id = %v, want %d", pending["id"], reqID)
	}
	if pending["from_nickname"] != "玩家joiner" {
		t.Fatalf("from_nickname = %v, want 玩家joiner", pending["from_nickname"])
	}

	// 非接收方不能越权同意
	w = doRequest(t, r, "POST", fmt.Sprintf("%s/%d/accept", base, reqID), joiner, map[string]string{})
	assertStatus(t, w, http.StatusForbidden)

	// creator 同意 → 双方座位互换
	w = doRequest(t, r, "POST", fmt.Sprintf("%s/%d/accept", base, reqID), creator, map[string]string{})
	assertStatus(t, w, http.StatusOK)

	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), creator, nil)
	assertStatus(t, w, http.StatusOK)
	players := parseJSON(t, w)["players"].([]interface{})
	if players[0].(map[string]interface{})["nickname"] != "玩家joiner" {
		t.Fatalf("seat1 = %v, want 玩家joiner", players[0].(map[string]interface{})["nickname"])
	}

	// 处理后不应再有待处理申请
	w = doRequest(t, r, "GET", base+"/pending", creator, nil)
	assertStatus(t, w, http.StatusOK)
	if parseJSON(t, w)["request"] != nil {
		t.Fatal("pending request should be nil after accepted")
	}

	// 发起人（joiner）能查到自己那条申请的最终结果 + 对方昵称
	w = doRequest(t, r, "GET", base+"/pending", joiner, nil)
	assertStatus(t, w, http.StatusOK)
	out := parseJSON(t, w)["outgoing"].(map[string]interface{})
	if out["status"] != "accepted" {
		t.Fatalf("outgoing status = %v, want accepted", out["status"])
	}
	if out["to_nickname"] != "玩家creator" {
		t.Fatalf("to_nickname = %v, want 玩家creator", out["to_nickname"])
	}

	// 拒绝流程：joiner 再申请一次（此时在 1 位），creator 拒绝
	w = doRequest(t, r, "POST", base, joiner, map[string]int{"target_seat": 2})
	assertStatus(t, w, http.StatusCreated)
	reqID2 := int64(parseJSON(t, w)["request"].(map[string]interface{})["id"].(float64))
	w = doRequest(t, r, "POST", fmt.Sprintf("%s/%d/reject", base, reqID2), creator, map[string]string{})
	assertStatus(t, w, http.StatusOK)
	w = doRequest(t, r, "GET", base+"/pending", joiner, nil)
	assertStatus(t, w, http.StatusOK)
	if out2 := parseJSON(t, w)["outgoing"].(map[string]interface{}); out2["status"] != "rejected" {
		t.Fatalf("outgoing status = %v, want rejected", out2["status"])
	}
}

// TestListAdjustmentsVisibleToAllPlayers：流水账单对全桌可见，不能只有台主看得到。
func TestListAdjustmentsVisibleToAllPlayers(t *testing.T) {
	r, _, _ := testSetup(t)
	creator := loginAndAuth(t, r, "creator")
	joiner := loginAndAuth(t, r, "joiner")

	w := doRequest(t, r, "POST", "/api/v1/games", creator, map[string]string{"request_id": "r1"})
	assertStatus(t, w, http.StatusCreated)
	inviteToken := parseJSON(t, w)["invite_token"].(string)
	w = doRequest(t, r, "POST", "/api/v1/games/join", joiner, map[string]string{"invite_token": inviteToken, "request_id": "r2"})
	assertStatus(t, w, http.StatusCreated)
	gameID := int64(parseJSON(t, w)["game_id"].(float64))

	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), creator, nil)
	assertStatus(t, w, http.StatusOK)
	roundID := int64(parseJSON(t, w)["round_id"].(float64))

	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), creator, nil)
	assertStatus(t, w, http.StatusOK)
	var toPlayerID int64
	for _, p := range parseJSON(t, w)["players"].([]interface{}) {
		pm := p.(map[string]interface{})
		if pm["nickname"] == "玩家joiner" {
			toPlayerID = int64(pm["player_id"].(float64))
		}
	}
	if toPlayerID == 0 {
		t.Fatal("joiner player_id not found")
	}

	// 台主转分给 joiner（auto_accept 立即生效）
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/adjustments", gameID, roundID), creator,
		map[string]interface{}{
			"to_player_id":    toPlayerID,
			"adjustment_type": "supplement",
			"amount":          4,
			"auto_accept":     true,
			"request_id":      "adj-auto",
		})
	assertStatus(t, w, http.StatusCreated)

	// 非台主（joiner）必须能看到这笔记录
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/adjustments", gameID), joiner, nil)
	assertStatus(t, w, http.StatusOK)
	adjs := parseJSON(t, w)["adjustments"].([]interface{})
	if len(adjs) != 1 {
		t.Fatalf("joiner adjustments = %d, want 1", len(adjs))
	}
}

// createGame4P 开一桌并凑满 4 人（2 人自动开局后第 3/4 人继续凑脚加入）。
func createGame4P(t *testing.T, r *gin.Engine) (int64, []string) {
	t.Helper()
	creator := loginAndAuth(t, r, "p1")
	w := doRequest(t, r, "POST", "/api/v1/games", creator, map[string]string{"request_id": "r1"})
	assertStatus(t, w, http.StatusCreated)
	inviteToken := parseJSON(t, w)["invite_token"].(string)
	auths := []string{creator}
	var gameID int64
	for i, code := range []string{"p2", "p3", "p4"} {
		auth := loginAndAuth(t, r, code)
		w = doRequest(t, r, "POST", "/api/v1/games/join", auth, map[string]string{"invite_token": inviteToken, "request_id": fmt.Sprintf("j%d", i)})
		assertStatus(t, w, http.StatusCreated)
		gameID = int64(parseJSON(t, w)["game_id"].(float64))
		auths = append(auths, auth)
	}
	return gameID, auths
}

// playRound 全员提交分数并锁定该局。
func playRound(t *testing.T, r *gin.Engine, gameID, roundID int64, auths []string, scores []int) {
	t.Helper()
	for i, auth := range auths {
		w := doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth,
			map[string]interface{}{"score": scores[i], "request_id": fmt.Sprintf("s-%d-%d", roundID, i)})
		assertStatus(t, w, http.StatusOK)
	}
	w := doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/lock", gameID, roundID), auths[0],
		map[string]string{"request_id": fmt.Sprintf("lock-%d", roundID)})
	assertStatus(t, w, http.StatusOK)
}

func TestRankSettleOnEnd(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auths := createGame4P(t, r)

	// 第 1 局：+40 +10 -20 -30
	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auths[0], nil)
	assertStatus(t, w, http.StatusOK)
	round1 := int64(parseJSON(t, w)["round_id"].(float64))
	playRound(t, r, gameID, round1, auths, []int{40, 10, -20, -30})

	// 第 2 局：+5 +5 -25 +15
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds", gameID), auths[0], map[string]string{"request_id": "n2"})
	assertStatus(t, w, http.StatusCreated)
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auths[0], nil)
	round2 := int64(parseJSON(t, w)["round_id"].(float64))
	playRound(t, r, gameID, round2, auths, []int{5, 5, -25, 15})

	// 散台（总分：p1 +45 胜 / p2 +15 平 / p4 -15 平 / p3 -45 负）
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auths[0], map[string]string{"request_id": "e1"})
	assertStatus(t, w, http.StatusOK)

	// p1：胜 +1 星
	w = doRequest(t, r, "GET", "/api/v1/rank/me", auths[0], nil)
	assertStatus(t, w, http.StatusOK)
	m := parseJSON(t, w)
	if m["stars"].(float64) != 1 || m["wins"].(float64) != 1 || m["streak"].(float64) != 1 || m["points"].(float64) != 45 {
		t.Fatalf("p1 rank = %v", m)
	}
	if tier := m["tier"].(map[string]interface{}); tier["tier_short"] != "新手" || tier["stars_in_tier"].(float64) != 1 {
		t.Fatalf("p1 tier = %v", tier)
	}

	// p3：末位 -1 星，但新手 0 星保底不掉
	w = doRequest(t, r, "GET", "/api/v1/rank/me", auths[2], nil)
	m = parseJSON(t, w)
	if m["stars"].(float64) != 0 || m["losses"].(float64) != 1 || m["points"].(float64) != -45 {
		t.Fatalf("p3 rank = %v", m)
	}

	// p4：第三名（-15）按名次为平，不扣星
	w = doRequest(t, r, "GET", "/api/v1/rank/me", auths[3], nil)
	m = parseJSON(t, w)
	if m["stars"].(float64) != 0 || m["draws"].(float64) != 1 {
		t.Fatalf("p4 rank = %v, want draw no star change", m)
	}

	// 历史详情带排位变动
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/history", gameID), auths[0], nil)
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	if rc, ok := m["rank_changes"].([]interface{}); !ok || len(rc) != 4 {
		t.Fatalf("rank_changes = %v, want 4 entries", m["rank_changes"])
	}
	if players, ok := m["players"].([]interface{}); !ok || len(players) != 4 {
		t.Fatalf("players = %v, want 4", m["players"])
	}

	// 记录页标签筛选：p1 能按「胜」筛到，p3 按「负」筛到；日期筛选命中
	w = doRequest(t, r, "GET", "/api/v1/games/history?result=win", auths[0], nil)
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	if m["total"].(float64) != 1 {
		t.Fatalf("history result=win total = %v", m["total"])
	}
	g := m["games"].([]interface{})[0].(map[string]interface{})
	if g["my_score"].(float64) != 45 || g["my_rank"].(float64) != 1 || g["is_ranked"] != true {
		t.Fatalf("history item = %v", g)
	}

	w = doRequest(t, r, "GET", "/api/v1/games/history?result=lose", auths[2], nil)
	m = parseJSON(t, w)
	if m["total"].(float64) != 1 {
		t.Fatalf("history result=lose total = %v", m["total"])
	}

	w = doRequest(t, r, "GET", "/api/v1/games/history?days=7", auths[0], nil)
	m = parseJSON(t, w)
	if m["total"].(float64) != 1 {
		t.Fatalf("history days=7 total = %v", m["total"])
	}

	// 分页字段
	w = doRequest(t, r, "GET", "/api/v1/games/history?page=1&page_size=20", auths[0], nil)
	m = parseJSON(t, w)
	if _, ok := m["has_more"]; !ok {
		t.Fatal("missing has_more")
	}
}

func TestRoomExclusivity(t *testing.T) {
	r, _, _ := testSetup(t)
	creator := loginAndAuth(t, r, "ex-a")
	joiner := loginAndAuth(t, r, "ex-b")
	other := loginAndAuth(t, r, "ex-c")

	// creator 开台，joiner 加入（2 人自动开局）
	w := doRequest(t, r, "POST", "/api/v1/games", creator, map[string]string{"request_id": "ex-1"})
	assertStatus(t, w, http.StatusCreated)
	game1 := int64(parseJSON(t, w)["game_id"].(float64))
	invite1 := parseJSON(t, w)["invite_token"].(string)
	w = doRequest(t, r, "POST", "/api/v1/games/join", joiner, map[string]string{"invite_token": invite1, "request_id": "ex-2"})
	assertStatus(t, w, http.StatusCreated)

	// creator 已有进行中的牌台：再开一张 → 409 并返回现有牌台 ID
	w = doRequest(t, r, "POST", "/api/v1/games", creator, map[string]string{"request_id": "ex-3"})
	assertStatus(t, w, http.StatusConflict)
	m := parseJSON(t, w)
	if m["code"] != "ALREADY_IN_GAME" || int64(m["game_id"].(float64)) != game1 {
		t.Fatalf("create conflict = %v", m)
	}

	// other 开第二张台，joiner 想加入 → 409
	w = doRequest(t, r, "POST", "/api/v1/games", other, map[string]string{"request_id": "ex-4"})
	assertStatus(t, w, http.StatusCreated)
	invite2 := parseJSON(t, w)["invite_token"].(string)
	w = doRequest(t, r, "POST", "/api/v1/games/join", joiner, map[string]string{"invite_token": invite2, "request_id": "ex-5"})
	assertStatus(t, w, http.StatusConflict)
	if m := parseJSON(t, w); m["code"] != "ALREADY_IN_GAME" {
		t.Fatalf("join conflict = %v", m)
	}

	// creator 取消自己的台后释放，可再开
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/cancel", game1), creator, map[string]string{"request_id": "ex-6"})
	assertStatus(t, w, http.StatusOK)
	w = doRequest(t, r, "POST", "/api/v1/games", creator, map[string]string{"request_id": "ex-7"})
	assertStatus(t, w, http.StatusCreated)
}

func TestStartGameNotEnoughPlayers(t *testing.T) {
	r, _, _ := testSetup(t)
	auth := loginAndAuth(t, r, "creator")

	w := doRequest(t, r, "POST", "/api/v1/games", auth, map[string]string{"request_id": "r1"})
	m := parseJSON(t, w)
	gameID := int64(m["game_id"].(float64))

	// Try to start with 1 player
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/start", gameID), auth, map[string]string{"request_id": "r2"})
	assertStatus(t, w, http.StatusBadRequest)
}

func TestCancelGame(t *testing.T) {
	r, _, _ := testSetup(t)
	auth := loginAndAuth(t, r, "creator")

	w := doRequest(t, r, "POST", "/api/v1/games", auth, map[string]string{"request_id": "r1"})
	m := parseJSON(t, w)
	gameID := int64(m["game_id"].(float64))

	// Cancel
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/cancel", gameID), auth, map[string]string{"request_id": "r2"})
	assertStatus(t, w, http.StatusOK)
}

func TestCancelActiveGameWithoutScores(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auth1, _ := createGameAndStart(t, r)

	// 已自动开局但还没有入账的局：仍可取消开台
	w := doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/cancel", gameID), auth1, map[string]string{"request_id": "r2"})
	assertStatus(t, w, http.StatusOK)
}

func TestCancelWithScoresRejected(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auth1, auth2 := createGameAndStart(t, r)

	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	roundID := int64(parseJSON(t, w)["round_id"].(float64))

	// 双方提交并锁定一局，产生记分记录
	w = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth1,
		map[string]interface{}{"score": 16, "request_id": "sub1"})
	assertStatus(t, w, http.StatusOK)
	w = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth2,
		map[string]interface{}{"score": -16, "request_id": "sub2"})
	assertStatus(t, w, http.StatusOK)
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/lock", gameID, roundID), auth1,
		map[string]string{"request_id": "lock1"})
	assertStatus(t, w, http.StatusOK)

	// 有记分记录：不能取消，只能散台结算
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/cancel", gameID), auth1, map[string]string{"request_id": "r2"})
	assertStatus(t, w, http.StatusBadRequest)
	if m := parseJSON(t, w); m["code"] != "GAME_HAS_SCORES" {
		t.Fatalf("code = %v, want GAME_HAS_SCORES", m["code"])
	}
}

// ---------------------------------------------------------------------------
// Round and submission tests
// ---------------------------------------------------------------------------

func TestFullRoundFlow(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auth1, auth2 := createGameAndStart(t, r)

	// Get current round
	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	m := parseJSON(t, w)
	if m["round_number"].(float64) != 1 {
		t.Fatalf("round_number = %v, want 1", m["round_number"])
	}
	if m["status"] != "open" {
		t.Fatalf("status = %v, want open", m["status"])
	}

	roundID := int64(m["round_id"].(float64))

	// Player 1 submits +16
	w = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth1,
		map[string]interface{}{"score": 16, "request_id": "sub1"})
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	if m["my_submitted"] != true {
		t.Fatal("my_submitted should be true")
	}
	if m["submitted_count"].(float64) != 1 {
		t.Fatalf("submitted_count = %v, want 1", m["submitted_count"])
	}

	// Player 2 submits -16
	w = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth2,
		map[string]interface{}{"score": -16, "request_id": "sub2"})
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	if m["round_status"] != "review" {
		t.Fatalf("round_status = %v, want review", m["round_status"])
	}
	if m["submitted_count"].(float64) != 2 {
		t.Fatalf("submitted_count = %v, want 2", m["submitted_count"])
	}
	if int64(m["score_sum"].(float64)) != 0 {
		t.Fatalf("score_sum = %v, want 0", m["score_sum"])
	}

	// Lock round
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/lock", gameID, roundID), auth1,
		map[string]string{"request_id": "lock1"})
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	if m["status"] != "ready_for_next" {
		t.Fatalf("status = %v, want ready_for_next", m["status"])
	}
	if m["completed_rounds"].(float64) != 1 {
		t.Fatalf("completed_rounds = %v, want 1", m["completed_rounds"])
	}

	// Create next round
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds", gameID), auth1,
		map[string]string{"request_id": "next1"})
	assertStatus(t, w, http.StatusCreated)
	m = parseJSON(t, w)
	if m["round_number"].(float64) != 2 {
		t.Fatalf("round_number = %v, want 2", m["round_number"])
	}
}

func TestZeroSumFail(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auth1, auth2 := createGameAndStart(t, r)

	// Get round
	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	m := parseJSON(t, w)
	roundID := int64(m["round_id"].(float64))

	// Submit non-zero-sum
	w = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth1,
		map[string]interface{}{"score": 16, "request_id": "s1"})
	assertStatus(t, w, http.StatusOK)

	w = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth2,
		map[string]interface{}{"score": -8, "request_id": "s2"})
	assertStatus(t, w, http.StatusOK)

	// Try to lock — should fail (sum = 8)
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/lock", gameID, roundID), auth1,
		map[string]string{"request_id": "l1"})
	assertStatus(t, w, http.StatusBadRequest)
	m = parseJSON(t, w)
	if m["code"] != "ZERO_SUM_FAILED" {
		t.Fatalf("code = %v, want ZERO_SUM_FAILED", m["code"])
	}
}

// 散台时一笔流水都没有（局没打完、也没转分）：不再报错，而是按「无流水就删房间」
// 直接物理删除，响应带 dissolved 让前端回首页（原行为是 400「没有记分记录，无法结算」）。
func TestEndGameWithoutScoresDeletesRoom(t *testing.T) {
	r, _, s := testSetup(t)
	gameID, auth1, _ := createGameAndStart(t, r)

	w := doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auth1, map[string]string{"request_id": "e1"})
	assertStatus(t, w, http.StatusOK)
	if m := parseJSON(t, w); m["dissolved"] != true {
		t.Fatalf("dissolved = %v, want true", m["dissolved"])
	}
	if _, err := s.GetGame(gameID); err == nil {
		t.Fatal("无流水的散台应物理删除房间")
	}
}

func TestEndGameSuccess(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auth1, auth2 := createGameAndStart(t, r)

	// Get round
	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	m := parseJSON(t, w)
	roundID := int64(m["round_id"].(float64))

	// Both submit zero-sum
	_ = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth1,
		map[string]interface{}{"score": 10, "request_id": "s1"})
	_ = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth2,
		map[string]interface{}{"score": -10, "request_id": "s2"})

	// Lock
	_ = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/lock", gameID, roundID), auth1,
		map[string]string{"request_id": "l1"})

	// End game
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auth1, map[string]string{"request_id": "e1"})
	assertStatus(t, w, http.StatusOK)
}

// ---------------------------------------------------------------------------
// Settlement test
// ---------------------------------------------------------------------------

func TestSettlement(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auth1, auth2 := createGameAndStart(t, r)

	// Round 1: +20 / -20
	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	m := parseJSON(t, w)
	roundID := int64(m["round_id"].(float64))

	_ = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth1,
		map[string]interface{}{"score": 20, "request_id": "s1"})
	_ = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth2,
		map[string]interface{}{"score": -20, "request_id": "s2"})
	_ = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/lock", gameID, roundID), auth1,
		map[string]string{"request_id": "l1"})

	// End game
	_ = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auth1, map[string]string{"request_id": "e1"})

	// Get settlement
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/settlement", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	if m["completed_rounds"].(float64) != 1 {
		t.Fatalf("completed_rounds = %v, want 1", m["completed_rounds"])
	}
	players := m["players"].([]interface{})
	if len(players) != 2 {
		t.Fatalf("players count = %d, want 2", len(players))
	}
	p0 := players[0].(map[string]interface{})
	if p0["rank"].(float64) != 1 {
		t.Fatalf("rank = %v, want 1", p0["rank"])
	}
}

// ---------------------------------------------------------------------------
// Adjustment test
// ---------------------------------------------------------------------------

func TestAdjustmentFlow(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auth1, auth2 := createGameAndStart(t, r)

	// Round 1: +10 / -10
	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	m := parseJSON(t, w)
	roundID := int64(m["round_id"].(float64))

	_ = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth1,
		map[string]interface{}{"score": 10, "request_id": "s1"})
	_ = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth2,
		map[string]interface{}{"score": -10, "request_id": "s2"})
	_ = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/lock", gameID, roundID), auth1,
		map[string]string{"request_id": "l1"})

	// Get game players to find player IDs
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	m = parseJSON(t, w)
	players := m["players"].([]interface{})
	var toPlayerID int64
	for _, p := range players {
		pMap := p.(map[string]interface{})
		if pMap["role"] == "player" {
			toPlayerID = int64(pMap["player_id"].(float64))
		}
	}

	// Create adjustment：给分一律直接生效（没有「待确认 → 对方确认」这一步）
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/adjustments", gameID, roundID), auth1,
		map[string]interface{}{
			"to_player_id":    toPlayerID,
			"adjustment_type": "supplement",
			"amount":          5,
			"reason":          "少记了5分",
			"request_id":      "adj1",
		})
	assertStatus(t, w, http.StatusCreated)
	m = parseJSON(t, w)
	adj := m["adjustment"].(map[string]interface{})
	if adj["status"] != "accepted" {
		t.Fatalf("给分 status = %v, want accepted（建单即生效）", adj["status"])
	}

	// Check settlement reflects adjustment（无需任何人确认即已计入）
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/settlement", gameID), auth1, nil)
	m = parseJSON(t, w)
	if m["adjustment_count"].(float64) != 1 {
		t.Fatalf("adjustment_count = %v, want 1", m["adjustment_count"])
	}

	// End game：散台后积分已结算，任何转分一律拒绝
	_ = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auth1, map[string]string{"request_id": "e1"})
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/adjustments", gameID, roundID), auth1,
		map[string]interface{}{
			"to_player_id":    toPlayerID,
			"adjustment_type": "supplement",
			"amount":          5,
			"request_id":      "adj2",
		})
	assertStatus(t, w, http.StatusBadRequest)
	if m = parseJSON(t, w); m["code"] != "GAME_ENDED" {
		t.Fatalf("adjustment after end code = %v, want GAME_ENDED", m["code"])
	}
}

// ---------------------------------------------------------------------------
// Open phase privacy test (PRD §2.3 rule 5)
// ---------------------------------------------------------------------------

func TestOpenPhaseHidesOtherScores(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auth1, auth2 := createGameAndStart(t, r)

	// Player 1 submits
	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	m := parseJSON(t, w)
	roundID := int64(m["round_id"].(float64))

	_ = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth1,
		map[string]interface{}{"score": 16, "request_id": "s1"})

	// Player 2 checks current round — should NOT see player 1's score
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth2, nil)
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	subs := m["submissions"].([]interface{})
	for _, s := range subs {
		sMap := s.(map[string]interface{})
		// Only see status, not score of others
		if !sMap["submitted"].(bool) {
			// Not submitted = score should be 0
			if sMap["score"].(float64) != 0 {
				t.Fatal("unsubmitted player should show score 0")
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Idempotent create next round test (PRD §2.2 rule 8)
// ---------------------------------------------------------------------------

func TestIdempotentNextRound(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auth1, auth2 := createGameAndStart(t, r)

	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	m := parseJSON(t, w)
	roundID := int64(m["round_id"].(float64))

	_ = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth1,
		map[string]interface{}{"score": 5, "request_id": "s1"})
	_ = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth2,
		map[string]interface{}{"score": -5, "request_id": "s2"})
	_ = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/lock", gameID, roundID), auth1,
		map[string]string{"request_id": "l1"})

	// Create next round twice
	w1 := doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds", gameID), auth1,
		map[string]string{"request_id": "n1"})
	assertStatus(t, w1, http.StatusCreated)
	m1 := parseJSON(t, w1)
	if m1["round_number"].(float64) != 2 {
		t.Fatalf("first: round_number = %v, want 2", m1["round_number"])
	}

	// Second request should also return round 2 (idempotent)
	w2 := doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds", gameID), auth2,
		map[string]string{"request_id": "n2"})
	m2 := parseJSON(t, w2)
	if m2["round_number"] == nil {
		t.Fatalf("second: round_number is nil, body: %s", w2.Body.String())
	}
	if m2["round_number"].(float64) != 2 {
		t.Fatalf("second: round_number = %v, want 2", m2["round_number"])
	}
}

// ---------------------------------------------------------------------------
// Auto-start / hide / leaderboard tests
// ---------------------------------------------------------------------------

// TestJoinAutoStart verifies a forming game auto-activates with round 1 as
// soon as the second player joins (房间页无需开始记分按钮).
func TestJoinAutoStart(t *testing.T) {
	r, _, _ := testSetup(t)

	creator := loginAndAuth(t, r, "autostart-c")
	// Empty name must yield the auto-generated default table name
	w := doRequest(t, r, "POST", "/api/v1/games", creator,
		map[string]string{"name": "", "request_id": "as-create"})
	assertStatus(t, w, http.StatusCreated)
	m := parseJSON(t, w)
	gameID := int64(m["game_id"].(float64))
	inviteToken := m["invite_token"].(string)
	if m["name"].(string) == "" {
		t.Fatal("game name should not be empty")
	}

	// Solo room: still forming, no round yet
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), creator, nil)
	assertStatus(t, w, http.StatusOK)
	if m = parseJSON(t, w); m["status"] != "forming" {
		t.Fatalf("solo room status = %v, want forming", m["status"])
	}

	// Second player joins → game auto-starts
	joiner := loginAndAuth(t, r, "autostart-j")
	w = doRequest(t, r, "POST", "/api/v1/games/join", joiner,
		map[string]string{"invite_token": inviteToken, "request_id": "as-join"})
	assertStatus(t, w, http.StatusCreated)
	m = parseJSON(t, w)
	if m["status"] != "active" {
		t.Fatalf("after 2nd join status = %v, want active", m["status"])
	}

	// Round 1 must exist for both players
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), creator, nil)
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	if m["current_round_number"] != float64(1) {
		t.Fatalf("current_round_number = %v, want 1", m["current_round_number"])
	}

	// Third/Fourth join while active: 开局后未满 4 人仍可继续凑脚（排位需要 4 人局）
	third := loginAndAuth(t, r, "autostart-t")
	w = doRequest(t, r, "POST", "/api/v1/games/join", third,
		map[string]string{"invite_token": inviteToken, "request_id": "as-join3"})
	assertStatus(t, w, http.StatusCreated)

	fourth := loginAndAuth(t, r, "autostart-f")
	w = doRequest(t, r, "POST", "/api/v1/games/join", fourth,
		map[string]string{"invite_token": inviteToken, "request_id": "as-join4"})
	assertStatus(t, w, http.StatusCreated)

	// Fifth join: 满 4 人后锁定，不再接受加入
	fifth := loginAndAuth(t, r, "autostart-5")
	w = doRequest(t, r, "POST", "/api/v1/games/join", fifth,
		map[string]string{"invite_token": inviteToken, "request_id": "as-join5"})
	assertStatus(t, w, http.StatusBadRequest)
}

// TestHideGame verifies hiding an ended/cancelled game from one's own history.
func TestHideGame(t *testing.T) {
	r, _, _ := testSetup(t)

	// Use a full game (start + end) to create a history entry,
	// since cancel now physically deletes games without scores.
	gameID, auth1, auth2 := createGameAndStart(t, r)

	// Lock a round with scores so the game has data, then end it
	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	roundID := int64(parseJSON(t, w)["round_id"].(float64))

	w = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth1,
		map[string]interface{}{"score": 8, "request_id": "h-sub1"})
	assertStatus(t, w, http.StatusOK)
	w = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth2,
		map[string]interface{}{"score": -8, "request_id": "h-sub2"})
	assertStatus(t, w, http.StatusOK)
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/lock", gameID, roundID), auth1,
		map[string]string{"request_id": "h-lock"})
	assertStatus(t, w, http.StatusOK)

	// End the game → lands in history list
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auth1, map[string]string{"request_id": "h-end"})
	assertStatus(t, w, http.StatusOK)

	w = doRequest(t, r, "GET", "/api/v1/games/history", auth1, nil)
	assertStatus(t, w, http.StatusOK)
	if m := parseJSON(t, w); m["total"] != float64(1) {
		t.Fatalf("history total = %v, want 1", m["total"])
	}

	// Hide it
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/hide", gameID), auth1,
		map[string]string{"request_id": "h-hide"})
	assertStatus(t, w, http.StatusOK)

	// Idempotent hide
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/hide", gameID), auth1,
		map[string]string{"request_id": "h-hide2"})
	assertStatus(t, w, http.StatusOK)

	w = doRequest(t, r, "GET", "/api/v1/games/history", auth1, nil)
	assertStatus(t, w, http.StatusOK)
	if m := parseJSON(t, w); m["total"] != float64(0) {
		t.Fatalf("history total after hide = %v, want 0", m["total"])
	}
}

// TestLeaderboardAndUserStats runs a full zero-sum game then checks the
// leaderboard and personal stats endpoints.
func TestLeaderboardAndUserStats(t *testing.T) {
	r, _, _ := testSetup(t)

	auth1 := loginAndAuth(t, r, "lb-a")
	auth2 := loginAndAuth(t, r, "lb-b")

	// 3 场满 4 人排位局，auth1 每场第一（+16）
	for gi := 0; gi < 3; gi++ {
		w := doRequest(t, r, "POST", "/api/v1/games", auth1, map[string]string{"request_id": fmt.Sprintf("lb-create-%d", gi)})
		assertStatus(t, w, http.StatusCreated)
		m := parseJSON(t, w)
		gameID := int64(m["game_id"].(float64))
		inviteToken := m["invite_token"].(string)

		w = doRequest(t, r, "POST", "/api/v1/games/join", auth2,
			map[string]string{"invite_token": inviteToken, "request_id": fmt.Sprintf("lb-join-%d", gi)})
		assertStatus(t, w, http.StatusCreated)

		// 再补两名玩家凑满 4 人（积分榜只计满 4 人局）
		auths := []string{auth1, auth2}
		for pi, code := range []string{"lb-c", "lb-d"} {
			ca := loginAndAuth(t, r, code)
			w = doRequest(t, r, "POST", "/api/v1/games/join", ca,
				map[string]string{"invite_token": inviteToken, "request_id": fmt.Sprintf("lb-join%d-%d", pi, gi)})
			assertStatus(t, w, http.StatusCreated)
			auths = append(auths, ca)
		}

		w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auths[0], nil)
		assertStatus(t, w, http.StatusOK)
		roundID := int64(parseJSON(t, w)["round_id"].(float64))
		playRound(t, r, gameID, roundID, auths, []int{16, 5, -8, -13})
		w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auths[0],
			map[string]string{"request_id": fmt.Sprintf("lb-end-%d", gi)})
		assertStatus(t, w, http.StatusOK)
	}

	// 2 人局不计入积分榜（积分榜与段位榜同口径：仅满 4 人局）
	w := doRequest(t, r, "POST", "/api/v1/games", auth1, map[string]string{"request_id": "lb-2p-create"})
	assertStatus(t, w, http.StatusCreated)
	m := parseJSON(t, w)
	gameID := int64(m["game_id"].(float64))
	inviteToken := m["invite_token"].(string)
	w = doRequest(t, r, "POST", "/api/v1/games/join", auth2,
		map[string]string{"invite_token": inviteToken, "request_id": "lb-2p-join"})
	assertStatus(t, w, http.StatusCreated)
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	m = parseJSON(t, w)
	roundID := int64(m["round_id"].(float64))
	w = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth1,
		map[string]interface{}{"score": 16, "request_id": "lb-2p-s1"})
	assertStatus(t, w, http.StatusOK)
	w = doRequest(t, r, "PUT", fmt.Sprintf("/api/v1/games/%d/rounds/%d/submission", gameID, roundID), auth2,
		map[string]interface{}{"score": -16, "request_id": "lb-2p-s2"})
	assertStatus(t, w, http.StatusOK)
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/lock", gameID, roundID), auth1,
		map[string]string{"request_id": "lb-2p-lock"})
	assertStatus(t, w, http.StatusOK)
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auth1,
		map[string]string{"request_id": "lb-2p-end"})
	assertStatus(t, w, http.StatusOK)

	// Leaderboard：只统计 4 人局 → 4 名玩家各 3 场
	w = doRequest(t, r, "GET", "/api/v1/leaderboard", auth1, nil)
	assertStatus(t, w, http.StatusOK)
	m = parseJSON(t, w)
	lb := m["leaderboard"].([]interface{})
	if len(lb) != 4 {
		t.Fatalf("leaderboard size = %d, want 4 (only 4-player games count)", len(lb))
	}
	first := lb[0].(map[string]interface{})
	if first["user_id"] == nil || first["win_rate"] != float64(100) {
		t.Fatalf("leaderboard[0] = %v, want the winner with 100%% win rate", first)
	}
	if first["best_streak"].(float64) != 3 {
		t.Fatalf("leaderboard[0] best_streak = %v, want 3", first["best_streak"])
	}
	if first["best_score"].(float64) != 16 {
		t.Fatalf("leaderboard[0] best_score = %v, want 16", first["best_score"])
	}
	tags := first["tags"].([]interface{})
	// v1.3 规则：连胜王需最高连胜 ≥ 4，本场景 3 连胜不应点亮
	for _, tag := range tags {
		if tag == "连胜王" {
			t.Fatalf("leaderboard[0] tags = %v, 连胜王 requires best_streak >= 4 (got %v)", tags, first["best_streak"])
		}
	}

	// 时间筛选：近 7 天命中
	w = doRequest(t, r, "GET", "/api/v1/leaderboard?days=7", auth1, nil)
	m = parseJSON(t, w)
	if len(m["leaderboard"].([]interface{})) != 4 {
		t.Fatalf("leaderboard days=7 size = %v, want 4", m["leaderboard"])
	}
}

// TestLeaveDoesNotBlockRoundLock 有人离座（软删除行）后：
//   - 剩下的在座玩家照样能提交、锁定本局，也能开下一局（进度只数在座人数）；
//   - 在座不足 4 人的台不算排位局（不结算星级），也不进积分榜。
func TestLeaveDoesNotBlockRoundLock(t *testing.T) {
	r, _, s := testSetup(t)
	gameID, auths := createGame4P(t, r)

	// p4 在无流水时离座（这是唯一允许离座的时机）
	w := doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/leave", gameID), auths[3], map[string]string{"request_id": "nl-leave"})
	assertStatus(t, w, http.StatusOK)

	// 进度只数在座（离座的人不再占位）
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auths[0], nil)
	assertStatus(t, w, http.StatusOK)
	m := parseJSON(t, w)
	round1 := int64(m["round_id"].(float64))
	if m["member_count"].(float64) != 3 {
		t.Fatalf("member_count = %v, want 3（离座的人不该再占位）", m["member_count"])
	}

	// 剩 3 人提交并锁定本局（playRound 内含锁定断言）
	playRound(t, r, gameID, round1, auths[:3], []int{10, -4, -6})

	// 锁定成功后能开下一局
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds", gameID), auths[0], map[string]string{"request_id": "nl-next"})
	assertStatus(t, w, http.StatusCreated)
	round2 := int64(parseJSON(t, w)["round_id"].(float64))
	playRound(t, r, gameID, round2, auths[:3], []int{5, 5, -10})

	// 散台：在座只有 3 人 → 不成排位局
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auths[0], map[string]string{"request_id": "nl-end"})
	assertStatus(t, w, http.StatusOK)

	var settled int64
	if err := s.DB.Model(&model.RankSettlement{}).Where("game_id = ?", gameID).Count(&settled).Error; err != nil {
		t.Fatalf("count rank settlements: %v", err)
	}
	if settled != 0 {
		t.Fatalf("rank_settlements = %d, want 0（在座不满 4 人不结算排位，离座者也不该白拿星）", settled)
	}
	w = doRequest(t, r, "GET", "/api/v1/rank/me", auths[0], nil)
	if m := parseJSON(t, w); m["total_games"].(float64) != 0 {
		t.Fatalf("rank total_games = %v, want 0", m["total_games"])
	}

	// 积分榜口径已改用远程版（peer-scope，不返回 me/me_rank），这里不再断言
}

// 台码要指向哪个版本的小程序：`?env_version=` 透传给微信，非法值直接拒。
// 微信默认是 release（正式版），所以不传/传空都按正式版处理。
func TestGameQRCodeEnvVersion(t *testing.T) {
	r, _, _ := testSetup(t)
	gameID, auths := createGame4P(t, r)
	base := fmt.Sprintf("/api/v1/games/%d/qrcode", gameID)

	cases := []struct {
		query string
		want  string
	}{
		{"", wechat.EnvVersionRelease},                     // 不传 → 正式版
		{"?env_version=", wechat.EnvVersionRelease},        // 空串 → 正式版
		{"?env_version=release", wechat.EnvVersionRelease}, // 正式版
		{"?env_version=trial", wechat.EnvVersionTrial},     // 体验版
		{"?env_version=develop", wechat.EnvVersionDevelop}, // 开发版
	}
	for _, tc := range cases {
		qrEnvVersionSeen = ""
		w := doRequest(t, r, "GET", base+tc.query, auths[0], nil)
		assertStatus(t, w, http.StatusOK)
		if qrEnvVersionSeen != tc.want {
			t.Errorf("query %q: env_version = %q, want %q", tc.query, qrEnvVersionSeen, tc.want)
		}
	}

	// 非法值直接拒，不要把垃圾丢给微信（微信会回 40097 invalid args）
	w := doRequest(t, r, "GET", base+"?env_version=release_error", auths[0], nil)
	assertStatus(t, w, http.StatusBadRequest)
}

// TestNicknameSyncToOngoingGames 修改昵称后：
//   - 进行中的局（forming/active）昵称快照同步；
//   - 已结束的局保留旧快照，不回溯历史记录。
func TestNicknameSyncToOngoingGames(t *testing.T) {
	r, _, s := testSetup(t)
	auth1 := loginAndAuth(t, r, "creator")
	auth2 := loginAndAuth(t, r, "joiner")

	// 建局 + 加入（forming）
	w := doRequest(t, r, "POST", "/api/v1/games", auth1, map[string]string{"name": "局A", "request_id": "r1"})
	assertStatus(t, w, http.StatusCreated)
	m := parseJSON(t, w)
	gameID := int64(m["game_id"].(float64))
	token := m["invite_token"].(string)
	w = doRequest(t, r, "POST", "/api/v1/games/join", auth2, map[string]string{"invite_token": token, "request_id": "r2"})
	assertStatus(t, w, http.StatusCreated)

	playerNicknames := func() map[string]bool {
		w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
		assertStatus(t, w, http.StatusOK)
		nicks := map[string]bool{}
		for _, p := range parseJSON(t, w)["players"].([]interface{}) {
			nicks[p.(map[string]interface{})["nickname"].(string)] = true
		}
		return nicks
	}

	// forming 局：joiner 改昵称 → 快照同步
	w = doRequest(t, r, "PUT", "/api/v1/user/profile", auth2, map[string]string{"nickname": "雀神阿佐"})
	assertStatus(t, w, http.StatusOK)
	if nicks := playerNicknames(); !nicks["雀神阿佐"] {
		t.Fatalf("forming 局未同步昵称: %v", nicks)
	}

	// start → active 局：creator 改昵称 → 快照同步
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/start", gameID), auth1, map[string]string{"request_id": "r3"})
	assertStatus(t, w, http.StatusOK)
	w = doRequest(t, r, "PUT", "/api/v1/user/profile", auth1, map[string]string{"nickname": "岭南雀宗"})
	assertStatus(t, w, http.StatusOK)
	if nicks := playerNicknames(); !nicks["岭南雀宗"] {
		t.Fatalf("active 局未同步昵称: %v", nicks)
	}

	// 已结束的局：保留旧快照，不回溯
	if err := s.DB.Model(&model.Game{}).Where("id = ?", gameID).Update("status", "ended").Error; err != nil {
		t.Fatalf("force end game: %v", err)
	}
	w = doRequest(t, r, "PUT", "/api/v1/user/profile", auth2, map[string]string{"nickname": "改名不回溯"})
	assertStatus(t, w, http.StatusOK)
	if nicks := playerNicknames(); nicks["改名不回溯"] || !nicks["雀神阿佐"] {
		t.Fatalf("历史局不应回溯昵称: %v", nicks)
	}
}

// TestJoinPushesGameRefresh 扫码进房必须即时推送：
// /games/join 没有 :game_id 路径参数，middleware.RoomSyncBroadcast 解析不到 gameID
// 会跳过广播（回归缺陷：台主要等 30s 慢轮询才能看到新人）。
// 这里起真 HTTP 服务，台主挂上 WS 长连接后另一人加入，断言台主秒收 {"type":"game"}。
func TestJoinPushesGameRefresh(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	s := store.New(db, logger.NewNop())
	if err := s.AutoMigrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	jwt := middleware.NewJWTManager("test-secret", 0)
	// 注意：ws.Dirty 固定广播到进程级 ws.Default，测试必须用同一个 hub
	hub := ws.Default
	authH := NewAuthHandler(s, jwt, wechat.NewMockClient(func(code string) (string, string, error) {
		return "wx_openid_" + code, "", nil
	}))
	gameH := NewGameHandler(s, jwt, wechat.NewMockQRClient(
		func(code string) (string, string, error) { return "wx_openid_" + code, "", nil },
		func(page, scene, envVersion string) ([]byte, error) { return []byte("mock-png-data"), nil },
	))

	r := gin.New()
	r.Use(middleware.RequestID())
	v1 := r.Group("/api/v1")
	v1.POST("/auth/login", authH.Login)
	auth := v1.Group("")
	auth.Use(jwt.Auth())
	auth.Use(middleware.RoomSyncBroadcast())
	{
		auth.POST("/games", gameH.CreateGame)
		auth.POST("/games/join", gameH.JoinGame)
	}
	v1.GET("/ws", NewWSHandler(s, jwt, hub).ServeWS)

	srv := httptest.NewServer(r)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// 台主登录建局
	auth1 := loginAndAuthURL(t, srv.URL, "creator")
	w := doRequestURL(t, srv.URL, "POST", "/api/v1/games", auth1, map[string]string{"name": "局A", "request_id": "r1"})
	assertStatus(t, w, http.StatusCreated)
	m := parseJSON(t, w)
	gameID := int64(m["game_id"].(float64))
	inviteToken := m["invite_token"].(string)

	// 台主以玩家身份挂上房间长连接
	wsConn, _, err := websocket.DefaultDialer.Dial(
		fmt.Sprintf("%s/api/v1/ws?token=%s&game_id=%d", wsURL,
			strings.TrimPrefix(auth1, "Bearer "), gameID), nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer wsConn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for hub.RoomSize(gameID) == 0 { // 等服务端注册完成，避免广播早于入册
		if time.Now().After(deadline) {
			t.Fatal("ws connection not registered in hub")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 玩家扫码进房（走 /games/join，无 :game_id 路径参数）
	auth2 := loginAndAuthURL(t, srv.URL, "joiner")
	w = doRequestURL(t, srv.URL, "POST", "/api/v1/games/join", auth2,
		map[string]string{"invite_token": inviteToken, "request_id": "r2"})
	assertStatus(t, w, http.StatusCreated)

	// 台主必须在 2s 内收到 "game" 刷新信号（服务端 ping 间隔 25s，不会被误认）
	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		_, raw, err := wsConn.ReadMessage()
		if err != nil {
			t.Fatalf("join 后未收到 game 刷新推送: %v", err)
		}
		var msg struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &msg) == nil && msg.Type == "game" {
			return
		}
	}
}

// loginAndAuthURL / doRequestURL：指向独立 httptest server 的变体（WS 端到端测试用）。
func loginAndAuthURL(t *testing.T, baseURL, code string) string {
	t.Helper()
	w := doRequestURL(t, baseURL, "POST", "/api/v1/auth/login", "",
		map[string]string{"code": code, "nickname": "玩家" + code})
	assertStatus(t, w, http.StatusOK)
	token := parseJSON(t, w)["token"].(string)
	return "Bearer " + token
}

func doRequestURL(t *testing.T, baseURL, method, path, auth string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req, err := http.NewRequest(method, baseURL+path, &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return &httptest.ResponseRecorder{
		Code:    resp.StatusCode,
		Body:    bytes.NewBuffer(raw),
		Flushed: true,
	}
}

// TestLeaderboardPeersScope 雀友榜口径：
//   - 入榜资格：与我同过 4 人台的雀友（从没和我同台的 G 不上榜）；
//   - 统计：这些雀友的所有 4 人局场次（C/E 和我各只同台 1 次但各打 2 场 → games=2）。
func TestLeaderboardPeersScope(t *testing.T) {
	r, _, _ := testSetup(t)

	// 建 4 人局并打完 1 局：creator + 3 名 joiner，scores 按座次计分
	play4p := func(prefix string, creator string, joiners []string, scores []int) {
		creatorAuth := loginAndAuth(t, r, creator)
		w := doRequest(t, r, "POST", "/api/v1/games", creatorAuth, map[string]string{"request_id": prefix + "-create"})
		assertStatus(t, w, http.StatusCreated)
		m := parseJSON(t, w)
		gameID := int64(m["game_id"].(float64))
		inviteToken := m["invite_token"].(string)
		auths := []string{creatorAuth}
		for i, code := range joiners {
			ja := loginAndAuth(t, r, code)
			w = doRequest(t, r, "POST", "/api/v1/games/join", ja,
				map[string]string{"invite_token": inviteToken, "request_id": fmt.Sprintf("%s-join-%d", prefix, i)})
			assertStatus(t, w, http.StatusCreated)
			auths = append(auths, ja)
		}
		w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auths[0], nil)
		assertStatus(t, w, http.StatusOK)
		roundID := int64(parseJSON(t, w)["round_id"].(float64))
		playRound(t, r, gameID, roundID, auths, scores)
		w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), auths[0],
			map[string]string{"request_id": prefix + "-end"})
		assertStatus(t, w, http.StatusOK)
	}

	// 局1：A,B,C,D；局2：A,B,E,F；局3（无 A）：C,D,E,G
	play4p("ps-g1", "ps-a", []string{"ps-b", "ps-c", "ps-d"}, []int{16, 5, -8, -13})
	play4p("ps-g2", "ps-a", []string{"ps-b", "ps-e", "ps-f"}, []int{10, -2, 3, -11})
	play4p("ps-g3", "ps-c", []string{"ps-d", "ps-e", "ps-g"}, []int{8, 1, 2, -11})

	authA := loginAndAuth(t, r, "ps-a")
	w := doRequest(t, r, "GET", "/api/v1/leaderboard", authA, nil)
	assertStatus(t, w, http.StatusOK)
	lb := parseJSON(t, w)["leaderboard"].([]interface{})

	gamesBy := map[string]float64{}
	for _, it := range lb {
		e := it.(map[string]interface{})
		nick := e["nickname"].(string)
		if nick == "玩家ps-g" {
			t.Fatalf("G（从未与 A 同台）不应上榜: %v", lb)
		}
		gamesBy[nick] = e["games"].(float64)
	}
	if len(lb) != 6 {
		t.Fatalf("leaderboard size = %d, want 6 (A~F, 无 G)", len(lb))
	}
	// 全量口径：C 参与局1+局3 = 2 场，E 参与局2+局3 = 2 场（各与 A 同台仅 1 场）
	for _, check := range []struct {
		nick string
		want float64
	}{
		{"玩家ps-a", 2}, {"玩家ps-b", 2}, {"玩家ps-c", 2}, {"玩家ps-d", 2}, {"玩家ps-e", 2}, {"玩家ps-f", 1},
	} {
		if gamesBy[check.nick] != check.want {
			t.Fatalf("%s games = %v, want %v（统计应为所有4人局而非仅与我同台）", check.nick, gamesBy[check.nick], check.want)
		}
	}
}

// TestHiddenGameExcludedFromStats 删除（软隐藏）记录后：
//   - /user/stats 与 /user/badges 不再把该局计入本人战绩/徽章；
//   - 雀友榜中本人不再因该局上榜/统计，其他人不受影响。
func TestHiddenGameExcludedFromStats(t *testing.T) {
	r, _, _ := testSetup(t)

	// A,B,C,D 打一场 4 人局，A 赢
	authA := loginAndAuth(t, r, "hg-a")
	auths := []string{authA}
	w := doRequest(t, r, "POST", "/api/v1/games", authA, map[string]string{"request_id": "hg-create"})
	assertStatus(t, w, http.StatusCreated)
	m := parseJSON(t, w)
	gameID := int64(m["game_id"].(float64))
	inviteToken := m["invite_token"].(string)
	for i, code := range []string{"hg-b", "hg-c", "hg-d"} {
		ja := loginAndAuth(t, r, code)
		w = doRequest(t, r, "POST", "/api/v1/games/join", ja,
			map[string]string{"invite_token": inviteToken, "request_id": fmt.Sprintf("hg-join-%d", i)})
		assertStatus(t, w, http.StatusCreated)
		auths = append(auths, ja)
	}
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), authA, nil)
	assertStatus(t, w, http.StatusOK)
	roundID := int64(parseJSON(t, w)["round_id"].(float64))
	playRound(t, r, gameID, roundID, auths, []int{16, 5, -8, -13})
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/end", gameID), authA,
		map[string]string{"request_id": "hg-end"})
	assertStatus(t, w, http.StatusOK)

	statsGames := func(auth string) float64 {
		w := doRequest(t, r, "GET", "/api/v1/user/stats", auth, nil)
		assertStatus(t, w, http.StatusOK)
		return parseJSON(t, w)["games"].(float64)
	}
	if statsGames(authA) != 1 {
		t.Fatalf("删除前 A games 应为 1")
	}

	// A 删除这场记录
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/hide", gameID), authA, nil)
	assertStatus(t, w, http.StatusOK)

	if g := statsGames(authA); g != 0 {
		t.Fatalf("删除后 A games = %v, want 0（我的页面不应再显示战绩）", g)
	}
	// 徽章同步排除：常客徽章要求 ≥20 场，删除后进度应为 0
	w = doRequest(t, r, "GET", "/api/v1/user/badges", authA, nil)
	assertStatus(t, w, http.StatusOK)
	badges := parseJSON(t, w)["badges"].([]interface{})
	for _, it := range badges {
		b := it.(map[string]interface{})
		if b["code"] == "regular" && b["current"].(float64) != 0 {
			t.Fatalf("删除后常客徽章进度 = %v, want 0", b["current"])
		}
	}
	// B 没删：战绩不受影响
	authB := loginAndAuth(t, r, "hg-b")
	if g := statsGames(authB); g != 1 {
		t.Fatalf("B 未删除，games = %v, want 1", g)
	}

	// 雀友榜：A 视角（唯一一场被自己删除）→ 空榜；B 视角 → B/C/D 仍在，A 不计该局
	w = doRequest(t, r, "GET", "/api/v1/leaderboard", authA, nil)
	assertStatus(t, w, http.StatusOK)
	if lb := parseJSON(t, w)["leaderboard"].([]interface{}); len(lb) != 0 {
		t.Fatalf("A 删除唯一一场后 leaderboard 应为空, got %v", lb)
	}
	w = doRequest(t, r, "GET", "/api/v1/leaderboard", authB, nil)
	assertStatus(t, w, http.StatusOK)
	lb := parseJSON(t, w)["leaderboard"].([]interface{})
	gamesBy := map[string]float64{}
	for _, it := range lb {
		e := it.(map[string]interface{})
		gamesBy[e["nickname"].(string)] = e["games"].(float64)
	}
	if gamesBy["玩家hg-a"] != 0 || len(lb) != 3 {
		t.Fatalf("B 视角榜单应只有 B/C/D（A 已删该局不计），got %v", gamesBy)
	}
}

func TestCreateGameModesAndDingLockRound(t *testing.T) {
	r, _, _ := testSetup(t)
	auth1 := loginAndAuth(t, r, "ding-a")
	auth2 := loginAndAuth(t, r, "ding-b")

	// 1. 默认开台：未传 mode 时默认推荐 "round" 锁局模式
	w := doRequest(t, r, "POST", "/api/v1/games", auth1, map[string]string{"name": "默认锁局台", "request_id": "r-def"})
	assertStatus(t, w, http.StatusCreated)
	m := parseJSON(t, w)
	if m["mode"] != "round" {
		t.Fatalf("default mode = %v, want round", m["mode"])
	}

	// 2. 自由模式开台
	authFree := loginAndAuth(t, r, "free-user")
	w = doRequest(t, r, "POST", "/api/v1/games", authFree, map[string]string{"name": "自由转分台", "mode": "free", "request_id": "r-free"})
	assertStatus(t, w, http.StatusCreated)
	mFree := parseJSON(t, w)
	if mFree["mode"] != "free" {
		t.Fatalf("free mode = %v, want free", mFree["mode"])
	}

	// 3. 锁局模式对局测试
	gameID := int64(m["game_id"].(float64))
	inviteToken := m["invite_token"].(string)

	// player 2 加入
	w = doRequest(t, r, "POST", "/api/v1/games/join", auth2, map[string]string{"invite_token": inviteToken, "request_id": "r-join"})
	assertStatus(t, w, http.StatusCreated)

	// 获取当前牌局详情：当前局应为第 1 局，收支全 0
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	gDetail := parseJSON(t, w)
	if gDetail["mode"] != "round" {
		t.Fatalf("game detail mode = %v, want round", gDetail["mode"])
	}
	if gDetail["current_round_number"].(float64) != 1 {
		t.Fatalf("current_round_number = %v, want 1", gDetail["current_round_number"])
	}
	roundScores := gDetail["current_round_scores"].([]interface{})
	if len(roundScores) != 2 {
		t.Fatalf("current_round_scores count = %d, want 2", len(roundScores))
	}
	for _, rs := range roundScores {
		if rs.(map[string]interface{})["score"].(float64) != 0 {
			t.Fatalf("initial round score should be 0, got %v", rs)
		}
	}

	// 3.1 规则验证：不考虑流局，无积分记录时不能锁局 (NO_ROUND_SCORES)
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/ding_lock", gameID), auth1,
		map[string]interface{}{"round_number": 1, "request_id": "ding-empty-1"})
	assertStatus(t, w, http.StatusBadRequest)
	errResp := parseJSON(t, w)
	if errResp["code"] != "NO_ROUND_SCORES" {
		t.Fatalf("expected NO_ROUND_SCORES when locking round without scores, got %v", errResp)
	}

	// 在第 1 局中，player 1 给 player 2 转分 8 分
	players := gDetail["players"].([]interface{})
	var p2ID int64
	for _, p := range players {
		pm := p.(map[string]interface{})
		if pm["nickname"] == "玩家ding-b" {
			p2ID = int64(pm["player_id"].(float64))
		}
	}
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/1/adjustments", gameID), auth1,
		map[string]interface{}{
			"to_player_id":    p2ID,
			"adjustment_type": "supplement",
			"amount":          8,
			"request_id":      "adj-r1",
		})
	assertStatus(t, w, http.StatusCreated)

	// 重新获取牌局：本局动态收支卡片反映 net 分值（p1: -8, p2: +8）
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	gDetail = parseJSON(t, w)
	roundScores = gDetail["current_round_scores"].([]interface{})
	for _, rs := range roundScores {
		rsm := rs.(map[string]interface{})
		if int64(rsm["player_id"].(float64)) == p2ID {
			if rsm["score"].(float64) != 8 {
				t.Fatalf("p2 net score = %v, want +8", rsm["score"])
			}
		} else {
			if rsm["score"].(float64) != -8 {
				t.Fatalf("p1 net score = %v, want -8", rsm["score"])
			}
		}
	}

	// 4. 叮叮拍钟锁局测试与幂等性验证
	// player 1 拍钟锁定第 1 局
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/ding_lock", gameID), auth1,
		map[string]interface{}{"round_number": 1, "request_id": "ding-1"})
	assertStatus(t, w, http.StatusOK)
	dingRes := parseJSON(t, w)
	if dingRes["already_locked"] != false {
		t.Fatalf("first ding lock already_locked = %v, want false", dingRes["already_locked"])
	}
	if dingRes["locked_round_number"].(float64) != 1 {
		t.Fatalf("locked_round_number = %v, want 1", dingRes["locked_round_number"])
	}
	if dingRes["current_round_number"].(float64) != 1 {
		t.Fatalf("current_round_number = %v, want 1", dingRes["current_round_number"])
	}

	// 几乎同时，player 2 也按了第 1 局的叮叮锁局按钮
	// 期望：幂等成功返回，already_locked 为 true，当前局保持为第 1 局 locked，不会跳到第 2 局！
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/ding_lock", gameID), auth2,
		map[string]interface{}{"round_number": 1, "request_id": "ding-1-duplicate"})
	assertStatus(t, w, http.StatusOK)
	dingRes2 := parseJSON(t, w)
	if dingRes2["already_locked"] != true {
		t.Fatalf("duplicate ding lock already_locked = %v, want true", dingRes2["already_locked"])
	}
	if dingRes2["current_round_number"].(float64) != 1 {
		t.Fatalf("current_round_number should remain 1, got %v", dingRes2["current_round_number"])
	}

	// 查牌台详情：第 1 局锁定后，状态为 locked，依然显示本局的分数（-8 / +8）
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	gDetail = parseJSON(t, w)
	if gDetail["current_round_number"].(float64) != 1 {
		t.Fatalf("current_round_number = %v, want 1", gDetail["current_round_number"])
	}
	if gDetail["current_round_status"] != "locked" {
		t.Fatalf("current_round_status = %v, want locked", gDetail["current_round_status"])
	}
	if gDetail["completed_rounds"].(float64) != 1 {
		t.Fatalf("completed_rounds = %v, want 1", gDetail["completed_rounds"])
	}
	roundScoresAfterLock := gDetail["current_round_scores"].([]interface{})
	for _, rs := range roundScoresAfterLock {
		rsm := rs.(map[string]interface{})
		if int64(rsm["player_id"].(float64)) == p2ID {
			if rsm["score"].(float64) != 8 {
				t.Fatalf("locked round should still show p2 score = 8, got %v", rsm["score"])
			}
		} else {
			if rsm["score"].(float64) != -8 {
				t.Fatalf("locked round should still show p1 score = -8, got %v", rsm["score"])
			}
		}
	}

	// 第 2 局：player 1 再次给 player 2 转分 6 分，自动开启第 2 局并关联新局
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/1/adjustments", gameID), auth1,
		map[string]interface{}{
			"to_player_id":    p2ID,
			"adjustment_type": "supplement",
			"amount":          6,
			"request_id":      "adj-r2",
		})
	assertStatus(t, w, http.StatusCreated)

	// 查牌台详情：自动步进至第 2 局，第 2 局动态收支反映新流水（-6 / +6），状态为 open
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	gDetail2 := parseJSON(t, w)
	if gDetail2["current_round_number"].(float64) != 2 {
		t.Fatalf("current_round_number = %v, want 2", gDetail2["current_round_number"])
	}
	if gDetail2["current_round_status"] != "open" {
		t.Fatalf("current_round_status = %v, want open", gDetail2["current_round_status"])
	}
	roundScores2 := gDetail2["current_round_scores"].([]interface{})
	for _, rs := range roundScores2 {
		rsm := rs.(map[string]interface{})
		if int64(rsm["player_id"].(float64)) == p2ID {
			if rsm["score"].(float64) != 6 {
				t.Fatalf("round 2 p2 score = %v, want 6", rsm["score"])
			}
		} else {
			if rsm["score"].(float64) != -6 {
				t.Fatalf("round 2 p1 score = %v, want -6", rsm["score"])
			}
		}
	}
}

func TestRoundModeRake(t *testing.T) {
	r, _, _ := testSetup(t)
	auth1 := loginAndAuth(t, r, "rake-p1")
	auth2 := loginAndAuth(t, r, "rake-p2")
	auth3 := loginAndAuth(t, r, "rake-p3")
	auth4 := loginAndAuth(t, r, "rake-p4")

	// 1. 开台：设置抽水总分 6 分，不传 rake_per_round，验证默认每局 2 分
	w := doRequest(t, r, "POST", "/api/v1/games", auth1, map[string]interface{}{
		"name":        "抽水测试台",
		"mode":        "round",
		"rake_target": 6,
		"request_id":  "rake-create-1",
	})
	assertStatus(t, w, http.StatusCreated)
	m := parseJSON(t, w)
	if m["rake_target"].(float64) != 6 {
		t.Fatalf("rake_target = %v, want 6", m["rake_target"])
	}
	if m["rake_per_round"].(float64) != 2 {
		t.Fatalf("default rake_per_round = %v, want 2", m["rake_per_round"])
	}

	gameID := int64(m["game_id"].(float64))
	inviteToken := m["invite_token"].(string)

	// p2, p3, p4 加入
	for i, auth := range []string{auth2, auth3, auth4} {
		w = doRequest(t, r, "POST", "/api/v1/games/join", auth, map[string]string{
			"invite_token": inviteToken,
			"request_id":   fmt.Sprintf("rake-join-%d", i+2),
		})
		assertStatus(t, w, http.StatusCreated)
	}

	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	gDetail := parseJSON(t, w)
	var p1ID, p2ID, p3ID, p4ID int64
	for _, p := range gDetail["players"].([]interface{}) {
		pm := p.(map[string]interface{})
		switch pm["nickname"] {
		case "玩家rake-p1":
			p1ID = int64(pm["player_id"].(float64))
		case "玩家rake-p2":
			p2ID = int64(pm["player_id"].(float64))
		case "玩家rake-p3":
			p3ID = int64(pm["player_id"].(float64))
		case "玩家rake-p4":
			p4ID = int64(pm["player_id"].(float64))
		}
	}
	_ = p1ID

	// 第 1 局：单人最高赢家（p2 赢 10 分），锁局后应从 p2 抽 2 分（累计抽水 2/6）
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/1/adjustments", gameID), auth1, map[string]interface{}{
		"to_player_id":    p2ID,
		"adjustment_type": "supplement",
		"amount":          10,
		"request_id":      "r1-adj-1",
	})
	assertStatus(t, w, http.StatusCreated)

	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/ding_lock", gameID), auth1, map[string]interface{}{
		"round_number": 1,
		"request_id":   "r1-ding",
	})
	assertStatus(t, w, http.StatusOK)

	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	g1 := parseJSON(t, w)
	if g1["rake_collected"].(float64) != 2 {
		t.Fatalf("after round 1 rake_collected = %v, want 2", g1["rake_collected"])
	}
	if g1["current_round_rake"].(float64) != 2 {
		t.Fatalf("round 1 current_round_rake = %v, want 2", g1["current_round_rake"])
	}
	if g1["rake_completed"] != false {
		t.Fatalf("after round 1 rake_completed = %v, want false", g1["rake_completed"])
	}
	// p2 净得应为 10 - 2 = 8
	for _, rs := range g1["current_round_scores"].([]interface{}) {
		rsm := rs.(map[string]interface{})
		if int64(rsm["player_id"].(float64)) == p2ID && rsm["score"].(float64) != 8 {
			t.Fatalf("round 1 p2 score after rake = %v, want 8", rsm["score"])
		}
	}

	// 第 2 局：3 人并列赢最高分（p2, p3, p4 各赢 5 分），每局默认抽 2 分，除以 3 有余数向上取整 = 每人抽 1 分，共抽 3 分（累计抽水 5/6）
	for i, pid := range []int64{p2ID, p3ID, p4ID} {
		w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/1/adjustments", gameID), auth1, map[string]interface{}{
			"to_player_id":    pid,
			"adjustment_type": "supplement",
			"amount":          5,
			"request_id":      fmt.Sprintf("r2-adj-%d", i+1),
		})
		assertStatus(t, w, http.StatusCreated)
	}
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/ding_lock", gameID), auth1, map[string]interface{}{
		"round_number": 2,
		"request_id":   "r2-ding",
	})
	assertStatus(t, w, http.StatusOK)

	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	g2 := parseJSON(t, w)
	if g2["rake_collected"].(float64) != 5 {
		t.Fatalf("after round 2 (3-way tie) rake_collected = %v, want 5", g2["rake_collected"])
	}
	if g2["current_round_rake"].(float64) != 3 {
		t.Fatalf("round 2 current_round_rake = %v, want 3", g2["current_round_rake"])
	}

	// 第 3 局（尾局）：剩余未抽额度 remaining = 6 - 5 = 1 分！p3 赢 8 分，最后一局最多只能抽满剩余的 1 分（累计抽水 6/6，标记已完成）
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/2/adjustments", gameID), auth1, map[string]interface{}{
		"to_player_id":    p3ID,
		"adjustment_type": "supplement",
		"amount":          8,
		"request_id":      "r3-adj-1",
	})
	assertStatus(t, w, http.StatusCreated)

	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/ding_lock", gameID), auth1, map[string]interface{}{
		"round_number": 3,
		"request_id":   "r3-ding",
	})
	assertStatus(t, w, http.StatusOK)

	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	g3 := parseJSON(t, w)
	if g3["rake_collected"].(float64) != 6 {
		t.Fatalf("after round 3 (capped at remaining) rake_collected = %v, want 6", g3["rake_collected"])
	}
	if g3["current_round_rake"].(float64) != 1 {
		t.Fatalf("round 3 current_round_rake = %v, want 1 (capped at remaining)", g3["current_round_rake"])
	}
	if g3["rake_completed"] != true {
		t.Fatalf("after round 3 rake_completed = %v, want true", g3["rake_completed"])
	}

	// 第 4 局：已抽满，锁局后不再抽水（current_round_rake = 0, rake_collected 保持 6）
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/3/adjustments", gameID), auth1, map[string]interface{}{
		"to_player_id":    p4ID,
		"adjustment_type": "supplement",
		"amount":          12,
		"request_id":      "r4-adj-1",
	})
	assertStatus(t, w, http.StatusCreated)

	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/ding_lock", gameID), auth1, map[string]interface{}{
		"round_number": 4,
		"request_id":   "r4-ding",
	})
	assertStatus(t, w, http.StatusOK)

	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	g4 := parseJSON(t, w)
	if g4["rake_collected"].(float64) != 6 {
		t.Fatalf("after round 4 rake_collected should stay 6, got %v", g4["rake_collected"])
	}
	if g4["current_round_rake"].(float64) != 0 {
		t.Fatalf("round 4 current_round_rake should be 0 after completion, got %v", g4["current_round_rake"])
	}
}
