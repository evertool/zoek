package handler

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/lk/zoek/backend/internal/model"
)

// TestRevokeAdjustmentRoundMode 锁局模式下本局未锁定前，发起人可撤回误转分并实时回退积分；
// 非发起人不可撤回，重复撤回幂等，拍钟锁局后不可撤回。
func TestRevokeAdjustmentRoundMode(t *testing.T) {
	r, _, s := testSetup(t)
	gameID, auth1, auth2 := createGameAndStart(t, r)

	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	roundID := int64(parseJSON(t, w)["round_id"].(float64))

	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	var p1ID, p2ID int64
	for _, p := range parseJSON(t, w)["players"].([]interface{}) {
		pm := p.(map[string]interface{})
		if pm["role"] == "owner" {
			p1ID = int64(pm["player_id"].(float64))
		} else {
			p2ID = int64(pm["player_id"].(float64))
		}
	}

	// 发起人（玩家1）给玩家2转 20 分
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/adjustments", gameID, roundID), auth1,
		map[string]interface{}{
			"to_player_id":    p2ID,
			"adjustment_type": "supplement",
			"amount":          20,
			"request_id":      "revoke-adj-1",
		})
	assertStatus(t, w, http.StatusCreated)
	adjID := int64(parseJSON(t, w)["adjustment"].(map[string]interface{})["id"].(float64))

	// 非发起人（玩家2）尝试撤回 → 403
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/adjustments/%d/revoke", gameID, adjID), auth2, nil)
	assertStatus(t, w, http.StatusForbidden)

	// 发起人撤回成功 → status=revoked，分数回退为 0
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/adjustments/%d/revoke", gameID, adjID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	resp := parseJSON(t, w)
	if resp["adjustment"].(map[string]interface{})["status"] != "revoked" {
		t.Fatalf("expected status=revoked, got %v", resp["adjustment"])
	}
	if resp["already_revoked"].(bool) {
		t.Fatalf("first revoke should not be already_revoked")
	}

	totals, err := s.GetGamePlayerTotals(gameID)
	if err != nil {
		t.Fatalf("GetGamePlayerTotals: %v", err)
	}
	if totals[p1ID] != 0 || totals[p2ID] != 0 {
		t.Fatalf("expected zero totals after revoke, got p1=%d p2=%d", totals[p1ID], totals[p2ID])
	}

	// 重复撤回幂等
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/adjustments/%d/revoke", gameID, adjID), auth1, nil)
	assertStatus(t, w, http.StatusOK)
	if !parseJSON(t, w)["already_revoked"].(bool) {
		t.Fatalf("second revoke should be already_revoked=true")
	}

	// 再转一笔 15 分，拍钟锁局后不可撤回
	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/adjustments", gameID, roundID), auth1,
		map[string]interface{}{
			"to_player_id":    p2ID,
			"adjustment_type": "supplement",
			"amount":          15,
			"request_id":      "revoke-adj-2",
		})
	assertStatus(t, w, http.StatusCreated)
	adjID2 := int64(parseJSON(t, w)["adjustment"].(map[string]interface{})["id"].(float64))

	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/ding_lock", gameID), auth1,
		map[string]interface{}{"round_number": 1, "request_id": "lock-r1"})
	assertStatus(t, w, http.StatusOK)

	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/adjustments/%d/revoke", gameID, adjID2), auth1, nil)
	assertStatus(t, w, http.StatusBadRequest)
	if code := parseJSON(t, w)["code"]; code != "ROUND_LOCKED" {
		t.Fatalf("locked round revoke code = %v, want ROUND_LOCKED", code)
	}
}

// TestRevokeAdjustmentFreeModeRejected 自由模式不开放撤回误转分。
func TestRevokeAdjustmentFreeModeRejected(t *testing.T) {
	r, _, s := testSetup(t)
	gameID, auth1, _ := createGameAndStart(t, r)

	// 将牌局切换为自由模式
	if err := s.DB.Model(&model.Game{}).Where("id = ?", gameID).Update("mode", model.GameModeFree).Error; err != nil {
		t.Fatalf("set free mode: %v", err)
	}

	w := doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d/rounds/current", gameID), auth1, nil)
	roundID := int64(parseJSON(t, w)["round_id"].(float64))
	w = doRequest(t, r, "GET", fmt.Sprintf("/api/v1/games/%d", gameID), auth1, nil)
	var p2ID int64
	for _, p := range parseJSON(t, w)["players"].([]interface{}) {
		pm := p.(map[string]interface{})
		if pm["role"] == "player" {
			p2ID = int64(pm["player_id"].(float64))
		}
	}

	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/rounds/%d/adjustments", gameID, roundID), auth1,
		map[string]interface{}{
			"to_player_id":    p2ID,
			"adjustment_type": "supplement",
			"amount":          10,
			"request_id":      "free-adj-1",
		})
	assertStatus(t, w, http.StatusCreated)
	adjID := int64(parseJSON(t, w)["adjustment"].(map[string]interface{})["id"].(float64))

	w = doRequest(t, r, "POST", fmt.Sprintf("/api/v1/games/%d/adjustments/%d/revoke", gameID, adjID), auth1, nil)
	assertStatus(t, w, http.StatusBadRequest)
	if code := parseJSON(t, w)["code"]; code != "REVOKE_NOT_ALLOWED" {
		t.Fatalf("free mode revoke code = %v, want REVOKE_NOT_ALLOWED", code)
	}
}
