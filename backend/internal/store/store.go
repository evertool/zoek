package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/lk/zoek/backend/internal/errs"
	"github.com/lk/zoek/backend/internal/logger"
	"github.com/lk/zoek/backend/internal/model"
	"github.com/lk/zoek/backend/internal/rank"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// Store provides all database operations for the zoek backend.
type Store struct {
	DB  *gorm.DB
	log *logger.Logger
}

// New creates a Store with the given GORM DB and logger.
func New(db *gorm.DB, log *logger.Logger) *Store {
	if log == nil {
		log = logger.NewNop()
	}
	return &Store{DB: db, log: log}
}

// NewFromConfig creates a Store from database config.
func NewFromConfig(driver, dsn, logLevel string, log *logger.Logger) (*Store, error) {
	if log == nil {
		log = logger.NewNop()
	}

	gormConfig := &gorm.Config{
		Logger: gormlogger.New(
			log.NewGORMWriter(),
			gormlogger.Config{
				SlowThreshold:             200 * time.Millisecond,
				LogLevel:                  gormlogger.LogLevel(logger.GORMLogLevel(logLevel)),
				IgnoreRecordNotFoundError: true,
				Colorful:                  false,
			},
		),
	}

	// MySQL is the only supported database (PRD §7.1)
	db, err := gorm.Open(mysql.Open(dsn), gormConfig)
	_ = driver // kept for API compatibility
	if err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}

	// Ping immediately to catch connection errors (gorm.Open is lazy for MySQL)
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("get *sql.DB: %w", err)
	}
	if err := sqlDB.Ping(); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("ping database failed (driver=%s dsn=%s): %w", driver, dsn, err)
	}

	return &Store{DB: db, log: log}, nil
}

// AutoMigrate runs GORM auto-migration for all models.
func (s *Store) AutoMigrate() error {
	if err := s.DB.AutoMigrate(
		&model.User{},
		&model.Game{},
		&model.GamePlayer{},
		&model.Round{},
		&model.RoundSubmission{},
		&model.ScoreAdjustment{},
		&model.GameHidden{},
		&model.RankSettlement{},
		&model.SeatSwapRequest{},
		&model.PropEvent{},
	); err != nil {
		return err
	}
	// seat 字段后加，旧数据按加入顺序回填座位号
	return s.backfillPlayerSeats()
}

// backfillPlayerSeats 为 seat=0 的**在座**玩家按加入顺序分配 1..4 中未被占用的最小编号。
// 只看 status=active：离座玩家的 seat 也是 0，但那是释放掉的座位，不该被回填。
func (s *Store) backfillPlayerSeats() error {
	var gameIDs []int64
	if err := s.DB.Model(&model.GamePlayer{}).
		Where("seat = 0 AND status = ?", model.PlayerStatusActive).
		Distinct().Pluck("game_id", &gameIDs).Error; err != nil {
		return err
	}
	for _, gameID := range gameIDs {
		var players []model.GamePlayer
		if err := s.DB.Where("game_id = ? AND status = ?", gameID, model.PlayerStatusActive).
			Order("joined_at ASC, id ASC").Find(&players).Error; err != nil {
			return err
		}
		used := map[int]bool{}
		for _, p := range players {
			if p.Seat >= 1 && p.Seat <= 4 {
				used[p.Seat] = true
			}
		}
		for _, p := range players {
			if p.Seat >= 1 && p.Seat <= 4 {
				continue
			}
			for seat := 1; seat <= 4; seat++ {
				if used[seat] {
					continue
				}
				used[seat] = true
				if err := s.DB.Model(&model.GamePlayer{}).Where("id = ?", p.ID).Update("seat", seat).Error; err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

// ===========================================================================
// User operations
// ===========================================================================

// FindOrCreateUser finds a user by openid, or creates a new one.
func (s *Store) FindOrCreateUser(openid, nickname, avatarURL string) (*model.User, error) {
	var user model.User
	err := s.DB.Where("openid = ?", openid).First(&user).Error
	if err == nil {
		return &user, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("query user: %w", err)
	}
	user = model.User{
		OpenID:    openid,
		Nickname:  nickname,
		AvatarURL: avatarURL,
	}
	if err := s.DB.Create(&user).Error; err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	return &user, nil
}

// GetUserByID retrieves a user by ID.
func (s *Store) GetUserByID(id int64) (*model.User, error) {
	var user model.User
	if err := s.DB.First(&user, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrNotFound
		}
		return nil, err
	}
	return &user, nil
}

// UpdateUserProfile updates nickname and avatar.
// avatarURL 应为服务器相对路径（如 /uploads/avatars/xxx.jpg）。
// 昵称+头像都有效时，同时将 ProfileCompleted 置 true；
// 昵称变更时同步进行中的局（forming/active）的昵称快照，历史局不动。
func (s *Store) UpdateUserProfile(id int64, nickname, avatarURL string) (*model.User, error) {
	updates := map[string]interface{}{}
	if nickname != "" {
		updates["nickname"] = nickname
	}
	if avatarURL != "" {
		updates["avatar_url"] = avatarURL
	}
	// 昵称+头像都有效 → 标记资料已完善
	if nickname != "" && avatarURL != "" {
		updates["profile_completed"] = true
	}
	if len(updates) == 0 {
		return s.GetUserByID(id)
	}
	if err := s.DB.Model(&model.User{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return nil, err
	}
	// 昵称变更时，同步进行中的局（forming/active）里的昵称快照；
	// 已结束的局（ended/expired/cancelled）保留旧快照，历史记录不回溯。
	if nickname != "" {
		var gameIDs []int64
		if err := s.DB.Model(&model.Game{}).
			Where("status IN ?", []string{"forming", "active"}).
			Pluck("id", &gameIDs).Error; err != nil {
			return nil, fmt.Errorf("sync nickname snapshot: %w", err)
		}
		if len(gameIDs) > 0 {
			if err := s.DB.Model(&model.GamePlayer{}).
				Where("user_id = ? AND game_id IN ?", id, gameIDs).
				Update("nickname_snapshot", nickname).Error; err != nil {
				return nil, fmt.Errorf("sync nickname snapshot: %w", err)
			}
		}
	}
	return s.GetUserByID(id)
}

// ===========================================================================
// Game operations
// ===========================================================================

// hashToken returns a SHA-256 hash of the invite token (PRD §7.3).
func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// CreateGame creates a new forming game with the creator as first player.
func (s *Store) CreateGame(creatorID int64, name, inviteToken, mode string, rakeTarget, rakePerRound int) (*model.Game, error) {
	if mode == "" || (mode != model.GameModeFree && mode != model.GameModeRound) {
		mode = model.GameModeRound // 默认推荐锁局模式
	}
	if mode != model.GameModeRound || rakeTarget <= 0 {
		rakeTarget = 0
		rakePerRound = 0
	} else {
		if rakePerRound <= 0 {
			rakePerRound = 2 // 默认每局抽 2 分
		}
		if rakePerRound > rakeTarget {
			rakePerRound = rakeTarget
		}
	}
	joinExpires := time.Now().Add(24 * time.Hour)
	game := model.Game{
		CreatorID:       creatorID,
		Name:            name,
		Mode:            mode,
		RakeTarget:      rakeTarget,
		RakePerRound:    rakePerRound,
		RakeCollected:   0,
		Status:          "forming",
		InviteTokenHash: hashToken(inviteToken),
		JoinExpiresAt:   &joinExpires,
		Version:         1,
	}
	if err := s.DB.Create(&game).Error; err != nil {
		return nil, fmt.Errorf("create game: %w", err)
	}

	// Add creator as first player.
	creator, _ := s.GetUserByID(creatorID)
	player := model.GamePlayer{
		GameID:           game.ID,
		UserID:           creatorID,
		NicknameSnapshot: creator.Nickname,
		Role:             "owner",
		Seat:             1,
		JoinedAt:         time.Now(),
	}
	if err := s.DB.Create(&player).Error; err != nil {
		return nil, fmt.Errorf("add creator as player: %w", err)
	}

	return &game, nil
}

// GetGame retrieves a game by ID.
func (s *Store) GetGame(gameID int64) (*model.Game, error) {
	var game model.Game
	if err := s.DB.First(&game, gameID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrNotFound
		}
		return nil, err
	}
	return &game, nil
}

// GetGameByInviteToken retrieves a game by its invite token hash.
func (s *Store) GetGameByInviteToken(token string) (*model.Game, error) {
	var game model.Game
	if err := s.DB.Where("invite_token_hash = ?", hashToken(token)).First(&game).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrInviteInvalid
		}
		return nil, err
	}
	return &game, nil
}

// GetActiveGames returns active and forming games for a user.
// 只算「在座」的牌局：被台主踢出/自己退出后留下的是 status=left 行，不应再出现在首页进行中列表。
func (s *Store) GetActiveGames(userID int64) ([]model.Game, error) {
	var games []model.Game
	err := s.DB.Where(
		"id IN (SELECT game_id FROM game_players WHERE user_id = ? AND status = ?) AND status IN ('forming', 'active')",
		userID, model.PlayerStatusActive).
		Order("updated_at DESC").Find(&games).Error
	return games, err
}

// GetUserActiveGameID 返回用户当前进行中（forming/active）的牌局 ID，excludeGameID 用于
// 「加入该局本身不算冲突」的场景；没有进行中的牌局返回 0。
func (s *Store) GetUserActiveGameID(userID, excludeGameID int64) (int64, error) {
	query := s.DB.Model(&model.Game{}).Where(
		"status IN ('forming', 'active') AND id IN (SELECT game_id FROM game_players WHERE user_id = ? AND status = ?)",
		userID, model.PlayerStatusActive)
	if excludeGameID > 0 {
		query = query.Where("id <> ?", excludeGameID)
	}
	var ids []int64
	if err := query.Order("updated_at DESC").Limit(1).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	return ids[0], nil
}

// GetHistoryGames returns ended/expired/cancelled games for a user with
// pagination, excluding games the user has hidden from their history.
// HistoryGameFilters 记录页筛选条件。
type HistoryGameFilters struct {
	Days int // 最近 N 天，0 = 全部
}

// GetHistoryGamesAll 返回用户全部历史牌局（按结束时间倒序）。
// 标签（胜/平/负）筛选需逐局比较得分，由 handler 配合 GetGamePlayerTotals 完成后分页。
func (s *Store) GetHistoryGamesAll(userID int64, f HistoryGameFilters) ([]model.Game, error) {
	query := s.DB.Model(&model.Game{}).Where(
		"id IN (SELECT game_id FROM game_players WHERE user_id = ?) AND status IN ('ended', 'expired', 'cancelled') "+
			"AND id NOT IN (SELECT game_id FROM game_hiddens WHERE user_id = ?)", userID, userID)
	if f.Days > 0 {
		cutoff := time.Now().AddDate(0, 0, -f.Days)
		query = query.Where("COALESCE(ended_at, created_at) >= ?", cutoff)
	}
	var games []model.Game
	if err := query.Order("COALESCE(ended_at, created_at) DESC").Find(&games).Error; err != nil {
		return nil, err
	}
	return games, nil
}

// GetGamePlayers returns 本局所有玩家行，**包含已离座（status=left）的**。
// 保留离座行的用途：流水账单 / 结算要按 player_id 反查昵称头像，
// 这些历史记录的外键还指着他（见 model.GamePlayer.Status 的说明）。
// 需要「此刻在座的都有谁」时用 GetActiveGamePlayers。
func (s *Store) GetGamePlayers(gameID int64) ([]model.GamePlayer, error) {
	var players []model.GamePlayer
	if err := s.DB.Where("game_id = ?", gameID).Order("seat ASC, joined_at ASC").Find(&players).Error; err != nil {
		return nil, err
	}
	return players, nil
}

// GetActiveGamePlayers returns 在座玩家（status=active），按座位排序。
func (s *Store) GetActiveGamePlayers(gameID int64) ([]model.GamePlayer, error) {
	var players []model.GamePlayer
	if err := s.DB.Where("game_id = ? AND status = ?", gameID, model.PlayerStatusActive).
		Order("seat ASC, joined_at ASC").Find(&players).Error; err != nil {
		return nil, err
	}
	return players, nil
}

// GetGamePlayer retrieves 当前在座的玩家行。
// 已离座的玩家视为「不在台上」，返回 ErrForbidden —— 这样退出/被踢之后
// 所有依赖 GetGamePlayer 做权限判断的接口都会自动拒绝他。
func (s *Store) GetGamePlayer(gameID, userID int64) (*model.GamePlayer, error) {
	var player model.GamePlayer
	if err := s.DB.Where("game_id = ? AND user_id = ? AND status = ?", gameID, userID, model.PlayerStatusActive).
		First(&player).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrForbidden
		}
		return nil, err
	}
	return &player, nil
}

// GetGamePlayerRow 取玩家行，**不管在座与否**。
// 用途：唯一的 uk_game_user 索引决定同一 (game,user) 只能有一行，
// 所以离座后重新入座必须复用旧行，不能新建。
func (s *Store) GetGamePlayerRow(gameID, userID int64) (*model.GamePlayer, error) {
	var player model.GamePlayer
	if err := s.DB.Where("game_id = ? AND user_id = ?", gameID, userID).First(&player).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrForbidden
		}
		return nil, err
	}
	return &player, nil
}

// CountGamePlayers returns 在座人数（不含已离座）。
func (s *Store) CountGamePlayers(gameID int64) (int64, error) {
	var count int64
	err := s.DB.Model(&model.GamePlayer{}).
		Where("game_id = ? AND status = ?", gameID, model.PlayerStatusActive).Count(&count).Error
	return count, err
}

// CountAdjustments 本局有几条转分（流水账单），**不限状态**。
// 与房间页流水账单列表同口径（rejected/cancelled 也会显示在列表里）。
// 用途：一旦有流水就不允许「退出房间 / 移出雀友」——必须走「结束散台」结算，
// 否则人走了账单挂在半空，没人能对得上账。
func (s *Store) CountAdjustments(gameID int64) (int64, error) {
	var count int64
	err := s.DB.Model(&model.ScoreAdjustment{}).Where("game_id = ?", gameID).Count(&count).Error
	return count, err
}

// HasGamePlayerRow 该用户在本局是否有玩家行——**包含已离座**的。
// 给「能不能看」的读接口用：离座的人仍应看得到牌台详情与最终找数；
// 而「能不能改」的写接口一律用 GetGamePlayer（只看在座）。
func (s *Store) HasGamePlayerRow(gameID, userID int64) (bool, error) {
	var count int64
	err := s.DB.Model(&model.GamePlayer{}).
		Where("game_id = ? AND user_id = ?", gameID, userID).Count(&count).Error
	return count > 0, err
}

// LeaveGamePlayer 把玩家标记为已离座并释放座位（自己退出 / 被台主移除都走这里）。
// 用软删除而不是 DELETE：round_submissions 与 score_adjustments 都有外键指向
// game_players(id)，物理删除会撞外键且丢失历史记分归属。
func (s *Store) LeaveGamePlayer(gameID, playerID int64) error {
	res := s.DB.Model(&model.GamePlayer{}).
		Where("id = ? AND game_id = ? AND status = ?", playerID, gameID, model.PlayerStatusActive).
		Updates(map[string]interface{}{
			"status": model.PlayerStatusLeft,
			"seat":   0, // 释放座位，freeSeat 才能重新分配
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errs.ErrNotInGame
	}
	return nil
}

// TransferGameOwner 换台主：同时改 games.creator_id 和两行的 role。
// 后端权限判断统一看 games.creator_id（CancelGame / EndGame / HideGame），
// 而 UI 上的「台主」金标看 game_players.role，两者必须同步，否则会出现
// 「没人能结束散台」或「金标和张冠李戴」的状态。
func (s *Store) TransferGameOwner(gameID, oldPlayerID, newPlayerID, newOwnerUserID int64) error {
	return s.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Game{}).Where("id = ?", gameID).
			Update("creator_id", newOwnerUserID).Error; err != nil {
			return err
		}
		if oldPlayerID > 0 {
			if err := tx.Model(&model.GamePlayer{}).Where("id = ?", oldPlayerID).
				Update("role", "player").Error; err != nil {
				return err
			}
		}
		return tx.Model(&model.GamePlayer{}).Where("id = ?", newPlayerID).
			Update("role", "owner").Error
	})
}

// GamePlayerTotal 一位玩家在一场牌局里的总得分（仅统计已锁定局）。
type GamePlayerTotal struct {
	GamePlayerID int64
	Total        int
}

// GetGamePlayerTotals 汇总一场牌局各玩家的锁定局总得分。
func (s *Store) GetGamePlayerTotals(gameID int64) (map[int64]int, error) {
	var rows []GamePlayerTotal
	err := s.DB.Table("round_submissions rs").
		Select("rs.game_player_id AS game_player_id, COALESCE(SUM(rs.score), 0) AS total").
		Joins("JOIN rounds r ON r.id = rs.round_id").
		Where("r.game_id = ? AND r.status IN ('ready_for_next', 'locked')", gameID).
		Group("rs.game_player_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	totals := make(map[int64]int, len(rows))
	for _, row := range rows {
		totals[row.GamePlayerID] = row.Total
	}
	// 已生效补退分（PRD §7.3：from -amount，to +amount），与结算页/雀友榜同口径
	adjs, err := s.GetAcceptedAdjustments(gameID)
	if err != nil {
		return nil, err
	}
	for _, adj := range adjs {
		totals[adj.FromPlayerID] -= adj.Amount
		if adj.AdjustmentType != "rake" {
			totals[adj.ToPlayerID] += adj.Amount
		}
	}
	return totals, nil
}

// SettleGameRank 散台后结算排位星级，仅 4 人局参与；重复调用幂等跳过。
// 在 EndGame 事务外调用（EndGame 先行落库），结算自身用事务保证原子性。
// 计分口径与结算页/雀友榜一致（AggregateSettlement）：已锁定局流水 + 已生效补退分。
// 注意：不可直接按 game_player_id 汇总 round_submissions——既漏掉补退分，
// 也未按 game_id 过滤，旧局残留提交会串进本局结算。
func (s *Store) SettleGameRank(gameID int64) error {
	agg, _, err := s.AggregateSettlement(gameID)
	if err != nil {
		return err
	}
	finalScores := make(map[int64]int, len(agg))
	for _, pt := range agg {
		finalScores[pt.PlayerID] = int(pt.TotalScore)
	}

	return s.Transaction(func(tx *gorm.DB) error {
		// 幂等：此局已结算过
		var settled int64
		if err := tx.Model(&model.RankSettlement{}).Where("game_id = ?", gameID).Count(&settled).Error; err != nil {
			return err
		}
		if settled > 0 {
			return nil
		}

		// 排位规定：只有在座满 4 人才结算。⚠️ 必须带 status 条件——离座玩家的行是软删除、
		// 永久留在 game_players 里，只看行数会让「凑到 4 人后有人离座、剩 3 人打完」的台照样
		// 结算排位（离座者白拿 ±星），也会让「离座后又补了新脚」的 5 行台算不进。
		var players []model.GamePlayer
		if err := tx.Where("game_id = ? AND status = ?", gameID, model.PlayerStatusActive).
			Order("seat ASC").Find(&players).Error; err != nil {
			return err
		}
		if len(players) != 4 {
			return nil // 排位规定：只有 4 人局参与排位
		}

		scores := make(map[int64]int, len(players))
		playerByID := make(map[int64]*model.GamePlayer, len(players))
		for i := range players {
			scores[players[i].ID] = finalScores[players[i].ID]
			playerByID[players[i].ID] = &players[i]
		}

		// 取玩家当前排位数据
		userIDs := make([]int64, 0, len(players))
		for _, gp := range players {
			userIDs = append(userIDs, gp.UserID)
		}
		var users []model.User
		if err := tx.Where("id IN ?", userIDs).Find(&users).Error; err != nil {
			return err
		}
		userByID := make(map[int64]*model.User, len(users))
		for i := range users {
			userByID[users[i].ID] = &users[i]
		}

		streaks := make(map[int64]int, len(players))
		for _, gp := range players {
			streaks[gp.ID] = userByID[gp.UserID].RankStreak
		}

		outcomes := rank.Settle(scores, streaks)
		for gpID, o := range outcomes {
			u := userByID[playerByID[gpID].UserID]

			newStars := u.RankStars + o.StarsDelta
			if newStars < 0 {
				newStars = 0 // 雀仔保底：0 星不再扣
			}
			if err := tx.Model(&model.User{}).Where("id = ?", u.ID).Updates(map[string]interface{}{
				"rank_stars":       newStars,
				"rank_wins":        u.RankWins + boolInt(o.Result == "win"),
				"rank_draws":       u.RankDraws + boolInt(o.Result == "draw"),
				"rank_losses":      u.RankLosses + boolInt(o.Result == "lose"),
				"rank_streak":      o.StreakAfter,
				"rank_best_streak": maxInt(u.RankBestStreak, o.StreakAfter),
				"rank_points":      u.RankPoints + scores[gpID],
			}).Error; err != nil {
				return err
			}
			if err := tx.Create(&model.RankSettlement{
				GameID:      gameID,
				UserID:      u.ID,
				Result:      o.Result,
				Score:       scores[gpID],
				StarsDelta:  newStars - u.RankStars, // 钳制后的实际变动
				BonusStars:  o.BonusStars,
				StreakAfter: o.StreakAfter,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// RankBestScore 用户排位局（4人局）单场最高得分。
func (s *Store) RankBestScore(userID int64) (int, error) {
	var best int
	err := s.DB.Raw("SELECT COALESCE(MAX(score), 0) FROM rank_settlements WHERE user_id = ?", userID).Scan(&best).Error
	return best, err
}

// RecalculateGameRank 已结束牌局的补退分生效后重排排位（PRD §3.2：散台后 24h 内
// 补退分仍可生效，生效即按最新口径重算胜负平/星级/净胜分）。
// 流程：回滚旧结算 → 按当前 AggregateSettlement 重新结算。
// streak 重建取该玩家本场之前最后一笔结算的 streak_after；若本场之后该玩家还有
// 更新的排位结算，则不动其当前 streak/best（只修胜负平/星/分），避免连锁重算。
func (s *Store) RecalculateGameRank(gameID int64) error {
	var settled int64
	if err := s.DB.Model(&model.RankSettlement{}).Where("game_id = ?", gameID).Count(&settled).Error; err != nil {
		return err
	}
	if settled == 0 {
		return s.SettleGameRank(gameID) // 尚未结算过 → 直接结一次
	}

	agg, _, err := s.AggregateSettlement(gameID)
	if err != nil {
		return err
	}
	finalScores := make(map[int64]int, len(agg))
	for _, pt := range agg {
		finalScores[pt.PlayerID] = int(pt.TotalScore)
	}

	return s.Transaction(func(tx *gorm.DB) error {
		var olds []model.RankSettlement
		if err := tx.Where("game_id = ?", gameID).Find(&olds).Error; err != nil {
			return err
		}
		if len(olds) == 0 {
			return nil // 并发下已被重排
		}

		// 与 SettleGameRank 同口径：只有在座满 4 人的台才谈得上重算
		// （离座行是软删除，只看行数会把 5 行 4 在座的台误判成非排位局而静默跳过）
		var players []model.GamePlayer
		if err := tx.Where("game_id = ? AND status = ?", gameID, model.PlayerStatusActive).
			Order("seat ASC").Find(&players).Error; err != nil {
			return err
		}
		if len(players) != 4 {
			return nil
		}
		playerByID := make(map[int64]*model.GamePlayer, len(players))
		for i := range players {
			playerByID[players[i].ID] = &players[i]
		}

		oldByUser := make(map[int64]*model.RankSettlement, len(olds))
		minIDByUser := make(map[int64]int64, len(olds))
		for i := range olds {
			o := &olds[i]
			oldByUser[o.UserID] = o
			if id, ok := minIDByUser[o.UserID]; !ok || o.ID < id {
				minIDByUser[o.UserID] = o.ID
			}
		}

		// 取玩家当前排位数据
		userIDs := make([]int64, 0, len(players))
		for _, gp := range players {
			userIDs = append(userIDs, gp.UserID)
		}
		var users []model.User
		if err := tx.Where("id IN ?", userIDs).Find(&users).Error; err != nil {
			return err
		}
		userByID := make(map[int64]*model.User, len(users))
		for i := range users {
			userByID[users[i].ID] = &users[i]
		}

		// 基准值 = 当前值回滚旧结算（内存计算，最终一次性写库，避免双写累计错）
		type userBase struct{ wins, draws, losses, stars, points int }
		base := make(map[int64]*userBase, len(players))
		for uid, old := range oldByUser {
			u := userByID[uid]
			if u == nil {
				continue
			}
			base[uid] = &userBase{
				wins:   u.RankWins - boolInt(old.Result == "win"),
				draws:  u.RankDraws - boolInt(old.Result == "draw"),
				losses: u.RankLosses - boolInt(old.Result == "lose"),
				stars:  maxInt(0, u.RankStars-old.StarsDelta),
				points: u.RankPoints - old.Score,
			}
		}

		// streak 重建：本场前最后一笔结算的 streak_after；本场后无更新结算才回写 streak
		streakBefore := make(map[int64]int, len(players))
		hasLater := make(map[int64]bool, len(players))
		for _, gp := range players {
			uid := gp.UserID
			old, ok := oldByUser[uid]
			if !ok {
				continue
			}
			var prev model.RankSettlement
			if err := tx.Where("user_id = ? AND game_id != ? AND id < ?", uid, gameID, old.ID).
				Order("id DESC").First(&prev).Error; err == nil {
				streakBefore[gp.ID] = prev.StreakAfter
			} else {
				streakBefore[gp.ID] = 0
			}
			var later int64
			if err := tx.Model(&model.RankSettlement{}).
				Where("user_id = ? AND game_id != ? AND id > ?", uid, gameID, old.ID).
				Count(&later).Error; err != nil {
				return err
			}
			hasLater[uid] = later > 0
		}

		scores := make(map[int64]int, len(players))
		for _, gp := range players {
			scores[gp.ID] = finalScores[gp.ID]
		}
		outcomes := rank.Settle(scores, streakBefore)
		for gpID, o := range outcomes {
			gp := playerByID[gpID]
			b := base[gp.UserID]
			old := oldByUser[gp.UserID]
			if b == nil || old == nil {
				continue
			}

			newStars := b.stars + o.StarsDelta
			if newStars < 0 {
				newStars = 0 // 雀仔保底：0 星不再扣
			}
			updates := map[string]interface{}{
				"rank_stars":       newStars,
				"rank_wins":        b.wins + boolInt(o.Result == "win"),
				"rank_draws":       b.draws + boolInt(o.Result == "draw"),
				"rank_losses":      b.losses + boolInt(o.Result == "lose"),
				"rank_points":      b.points + scores[gpID],
				"rank_streak":      o.StreakAfter,
				"rank_best_streak": maxInt(userByID[gp.UserID].RankBestStreak, o.StreakAfter),
			}
			if hasLater[gp.UserID] {
				// 本场后还有更新结算：streak 链归后续场次，保持现状
				delete(updates, "rank_streak")
				delete(updates, "rank_best_streak")
			}
			if err := tx.Model(&model.User{}).Where("id = ?", gp.UserID).Updates(updates).Error; err != nil {
				return err
			}
			if err := tx.Model(&model.RankSettlement{}).Where("id = ?", old.ID).Updates(map[string]interface{}{
				"result":       o.Result,
				"score":        scores[gpID],
				"stars_delta":  newStars - b.stars, // 钳制后的实际变动
				"bonus_stars":  o.BonusStars,
				"streak_after": o.StreakAfter,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// GetRankSettlements 一场牌局的排位结算记录。
func (s *Store) GetRankSettlements(gameID int64) ([]model.RankSettlement, error) {
	var rows []model.RankSettlement
	err := s.DB.Where("game_id = ?", gameID).Find(&rows).Error
	return rows, err
}

// CountLockedRoundsByGameIDs 批量统计各局已锁定局数。
func (s *Store) CountLockedRoundsByGameIDs(gameIDs []int64) (map[int64]int64, error) {
	var rows []struct {
		GameID int64
		Cnt    int64
	}
	err := s.DB.Model(&model.Round{}).
		Select("game_id, COUNT(*) AS cnt").
		Where("game_id IN ? AND status IN ('ready_for_next', 'locked')", gameIDs).
		Group("game_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.GameID] = row.Cnt
	}
	return out, nil
}

// GetPlayersByGameIDs 批量取多局玩家。
func (s *Store) GetPlayersByGameIDs(gameIDs []int64) ([]model.GamePlayer, error) {
	var players []model.GamePlayer
	err := s.DB.Where("game_id IN ?", gameIDs).Order("seat ASC, joined_at ASC").Find(&players).Error
	return players, err
}

// GetTotalsByGameIDs 批量取多局的各玩家锁定局总得分：game_id -> game_player_id -> total。
func (s *Store) GetTotalsByGameIDs(gameIDs []int64) (map[int64]map[int64]int, error) {
	var rows []struct {
		GameID       int64
		GamePlayerID int64
		Total        int
	}
	err := s.DB.Table("round_submissions rs").
		Select("r.game_id AS game_id, rs.game_player_id AS game_player_id, COALESCE(SUM(rs.score), 0) AS total").
		Joins("JOIN rounds r ON r.id = rs.round_id").
		Where("r.game_id IN ? AND r.status IN ('ready_for_next', 'locked')", gameIDs).
		Group("r.game_id, rs.game_player_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[int64]map[int64]int, len(gameIDs))
	for _, row := range rows {
		if out[row.GameID] == nil {
			out[row.GameID] = make(map[int64]int)
		}
		out[row.GameID][row.GamePlayerID] = row.Total
	}
	// 已生效补退分（PRD §7.3：from -amount，to +amount），与结算页/雀友榜同口径
	var adjs []model.ScoreAdjustment
	if err := s.DB.Where("game_id IN ? AND status = 'accepted'", gameIDs).Find(&adjs).Error; err != nil {
		return nil, err
	}
	for _, adj := range adjs {
		m := out[adj.GameID]
		if m == nil {
			m = make(map[int64]int)
			out[adj.GameID] = m
		}
		m[adj.FromPlayerID] -= adj.Amount
		if adj.AdjustmentType != "rake" {
			m[adj.ToPlayerID] += adj.Amount
		}
	}
	return out, nil
}

// GetRoundScoresByGameIDs 批量获取多场牌局中每个锁定局各玩家的本局净得分：game_id -> round_id -> game_player_id -> score。
func (s *Store) GetRoundScoresByGameIDs(gameIDs []int64) (map[int64]map[int64]map[int64]int, error) {
	out := make(map[int64]map[int64]map[int64]int, len(gameIDs))
	if len(gameIDs) == 0 {
		return out, nil
	}
	var rounds []model.Round
	if err := s.DB.Where("game_id IN ? AND status IN ('ready_for_next', 'locked')", gameIDs).Find(&rounds).Error; err != nil {
		return nil, err
	}
	roundIDs := make([]int64, 0, len(rounds))
	for _, r := range rounds {
		if out[r.GameID] == nil {
			out[r.GameID] = make(map[int64]map[int64]int)
		}
		out[r.GameID][r.ID] = make(map[int64]int)
		roundIDs = append(roundIDs, r.ID)
	}
	if len(roundIDs) == 0 {
		return out, nil
	}
	var subs []struct {
		GameID       int64
		RoundID      int64
		GamePlayerID int64
		Score        int
	}
	if err := s.DB.Table("round_submissions rs").
		Select("r.game_id AS game_id, rs.round_id AS round_id, rs.game_player_id AS game_player_id, rs.score AS score").
		Joins("JOIN rounds r ON r.id = rs.round_id").
		Where("rs.round_id IN ?", roundIDs).
		Scan(&subs).Error; err != nil {
		return nil, err
	}
	for _, sub := range subs {
		if out[sub.GameID] != nil && out[sub.GameID][sub.RoundID] != nil {
			out[sub.GameID][sub.RoundID][sub.GamePlayerID] += sub.Score
		}
	}
	var adjs []model.ScoreAdjustment
	if err := s.DB.Where("game_id IN ? AND round_id IN ? AND status = 'accepted'", gameIDs, roundIDs).Find(&adjs).Error; err != nil {
		return nil, err
	}
	for _, adj := range adjs {
		if out[adj.GameID] == nil || out[adj.GameID][adj.RoundID] == nil {
			continue
		}
		rm := out[adj.GameID][adj.RoundID]
		rm[adj.FromPlayerID] -= adj.Amount
		if adj.AdjustmentType != "rake" {
			rm[adj.ToPlayerID] += adj.Amount
		}
	}
	return out, nil
}

// CountAdjustmentsByGameIDs 批量统计各局的改分记录数。
func (s *Store) CountAdjustmentsByGameIDs(gameIDs []int64) (map[int64]int64, error) {
	var rows []struct {
		GameID int64
		Cnt    int64
	}
	err := s.DB.Model(&model.ScoreAdjustment{}).
		Select("game_id, COUNT(*) AS cnt").
		Where("game_id IN ?", gameIDs).
		Group("game_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.GameID] = row.Cnt
	}
	return out, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// JoinGame adds a user to a game as a player. 曾经离座的人会复用原来那一行重新入座。
func (s *Store) JoinGame(gameID, userID int64, nickname string) (*model.GamePlayer, error) {
	// 已经在座 → 幂等返回
	existing, err := s.GetGamePlayer(gameID, userID)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, errs.ErrForbidden) {
		return nil, err
	}

	// 曾经离座的行：uk_game_user 决定同一 (game,user) 不能再插一行，只能复用
	prev, prevErr := s.GetGamePlayerRow(gameID, userID)
	rejoin := prevErr == nil && prev.Status == model.PlayerStatusLeft

	// Check capacity
	count, err := s.CountGamePlayers(gameID)
	if err != nil {
		return nil, err
	}
	if count >= 4 {
		return nil, errs.ErrGameFull
	}

	seat, err := s.freeSeat(gameID)
	if err != nil {
		return nil, err
	}

	if rejoin {
		if err := s.DB.Model(&model.GamePlayer{}).Where("id = ?", prev.ID).
			Updates(map[string]interface{}{
				"status":            model.PlayerStatusActive,
				"seat":              seat,
				"nickname_snapshot": nickname,
				"joined_at":         time.Now(),
			}).Error; err != nil {
			return nil, err
		}
		prev.Status = model.PlayerStatusActive
		prev.Seat = seat
		prev.NicknameSnapshot = nickname
		return prev, nil
	}

	player := model.GamePlayer{
		GameID:           gameID,
		UserID:           userID,
		NicknameSnapshot: nickname,
		Role:             "player",
		Seat:             seat,
		Status:           model.PlayerStatusActive,
		JoinedAt:         time.Now(),
	}
	if err := s.DB.Create(&player).Error; err != nil {
		// Race condition: unique constraint violation
		return nil, errs.ErrGameFull
	}
	return &player, nil
}

// freeSeat returns the lowest unoccupied seat number (1-4) in the game.
// 只统计在座玩家：离座玩家的 seat 已归零，不会占位。
func (s *Store) freeSeat(gameID int64) (int, error) {
	var taken []int
	if err := s.DB.Model(&model.GamePlayer{}).
		Where("game_id = ? AND status = ?", gameID, model.PlayerStatusActive).
		Pluck("seat", &taken).Error; err != nil {
		return 0, err
	}
	used := make(map[int]bool, len(taken))
	for _, seat := range taken {
		used[seat] = true
	}
	for seat := 1; seat <= 4; seat++ {
		if !used[seat] {
			return seat, nil
		}
	}
	return 0, errs.ErrGameFull
}

// SwapToEmptySeat moves a player to an unoccupied seat immediately.
// Occupied seats need the other player's consent and are rejected here.
func (s *Store) SwapToEmptySeat(gameID, userID int64, targetSeat int) (*model.GamePlayer, error) {
	if targetSeat < 1 || targetSeat > 4 {
		return nil, errs.ErrInvalidInput
	}
	player, err := s.GetGamePlayer(gameID, userID)
	if err != nil {
		return nil, err
	}
	if player.Seat == targetSeat {
		return player, nil
	}
	var count int64
	if err := s.DB.Model(&model.GamePlayer{}).Where("game_id = ? AND seat = ?", gameID, targetSeat).Count(&count).Error; err != nil {
		return nil, err
	}
	if count > 0 {
		return nil, errs.ErrSeatOccupied
	}
	if err := s.DB.Model(&model.GamePlayer{}).Where("id = ?", player.ID).Update("seat", targetSeat).Error; err != nil {
		return nil, err
	}
	return s.GetGamePlayer(gameID, userID)
}

// CreateSwapRequest creates a pending seat swap request.
func (s *Store) CreateSwapRequest(req *model.SeatSwapRequest) error {
	return s.DB.Create(req).Error
}

// GetSwapRequest retrieves a swap request by ID.
func (s *Store) GetSwapRequest(id int64) (*model.SeatSwapRequest, error) {
	var req model.SeatSwapRequest
	if err := s.DB.First(&req, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrNotFound
		}
		return nil, err
	}
	return &req, nil
}

// GetPendingSwapRequestForUser returns the pending, unexpired swap request that
// targets the given user in the given game (nil when there is none).
func (s *Store) GetPendingSwapRequestForUser(gameID, userID int64) (*model.SeatSwapRequest, error) {
	var req model.SeatSwapRequest
	err := s.DB.
		Where("game_id = ? AND to_player_id IN (SELECT id FROM game_players WHERE game_id = ? AND user_id = ?)",
			gameID, gameID, userID).
		Where("status = ? AND expires_at > ?", "pending", time.Now()).
		Order("id DESC").First(&req).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &req, nil
}

// GetLatestSwapRequestFrom returns the newest swap request created by the given
// player in this game (any status), so the proposer can learn the outcome.
func (s *Store) GetLatestSwapRequestFrom(gameID, fromPlayerID int64) (*model.SeatSwapRequest, error) {
	var req model.SeatSwapRequest
	err := s.DB.Where("game_id = ? AND from_player_id = ?", gameID, fromPlayerID).
		Order("id DESC").First(&req).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &req, nil
}

// HasPendingSwapRequestFrom reports whether the player already has a pending
// (unexpired) swap request in this game, avoiding duplicate spam.
func (s *Store) HasPendingSwapRequestFrom(gameID, fromPlayerID int64) (bool, error) {
	var count int64
	err := s.DB.Model(&model.SeatSwapRequest{}).
		Where("game_id = ? AND from_player_id = ? AND status = ? AND expires_at > ?",
			gameID, fromPlayerID, "pending", time.Now()).
		Count(&count).Error
	return count > 0, err
}

// ResolveSwapRequest transitions a pending swap request to a final state.
func (s *Store) ResolveSwapRequest(id int64, expectedStatus, newStatus string) (*model.SeatSwapRequest, error) {
	req, err := s.GetSwapRequest(id)
	if err != nil {
		return nil, err
	}
	if req.Status != expectedStatus {
		return nil, errs.ErrSwapResolved
	}
	if time.Now().After(req.ExpiresAt) && newStatus != "expired" {
		return nil, errs.ErrSwapExpired
	}
	now := time.Now()
	updates := map[string]interface{}{"status": newStatus, "resolved_at": now}
	if err := s.DB.Model(&model.SeatSwapRequest{}).Where("id = ? AND status = ?", id, expectedStatus).
		Updates(updates).Error; err != nil {
		return nil, err
	}
	req.Status = newStatus
	req.ResolvedAt = &now
	return req, nil
}

// SwapSeats exchanges the seats of two players in the same game (transaction).
func (s *Store) SwapSeats(gameID, fromPlayerID, toPlayerID int64) error {
	return s.Transaction(func(tx *gorm.DB) error {
		var from, to model.GamePlayer
		if err := tx.Where("id = ? AND game_id = ?", fromPlayerID, gameID).First(&from).Error; err != nil {
			return err
		}
		if err := tx.Where("id = ? AND game_id = ?", toPlayerID, gameID).First(&to).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.GamePlayer{}).Where("id = ?", from.ID).Update("seat", to.Seat).Error; err != nil {
			return err
		}
		return tx.Model(&model.GamePlayer{}).Where("id = ?", to.ID).Update("seat", from.Seat).Error
	})
}

// UpdateGameStatus updates a game's status with optimistic locking.
func (s *Store) UpdateGameStatus(gameID int64, expectedStatus, newStatus string) (*model.Game, error) {
	var game model.Game
	if err := s.DB.First(&game, gameID).Error; err != nil {
		return nil, errs.ErrNotFound
	}
	if game.Status != expectedStatus {
		return nil, errs.New("GAME_STATE_CHANGED", "牌桌状态已变更", errs.ActionRefreshGame)
	}
	game.Status = newStatus
	now := time.Now()
	switch newStatus {
	case "active":
		game.StartedAt = &now
	case "ended":
		endedAt := now
		// 若该牌局距最后一笔流水已超过 5 小时超时阈值（陈旧遗留台被手动点散台），
		// ended_at 与 AutoExpireStaleGame 保持同口径，按最后一笔账时间归档，避免旧台混入近期记录
		var lastEntry time.Time
		var lastAdj model.ScoreAdjustment
		if err := s.DB.Where("game_id = ?", game.ID).Order("created_at DESC").First(&lastAdj).Error; err == nil {
			lastEntry = lastAdj.CreatedAt
		}
		var lastSub model.RoundSubmission
		if err := s.DB.Table("round_submissions").
			Joins("JOIN rounds r ON round_submissions.round_id = r.id").
			Where("r.game_id = ?", game.ID).
			Order("round_submissions.updated_at DESC").
			First(&lastSub).Error; err == nil && lastSub.UpdatedAt.After(lastEntry) {
			lastEntry = lastSub.UpdatedAt
		}
		if !lastEntry.IsZero() && now.Sub(lastEntry) >= gameAutoCleanAfter {
			endedAt = lastEntry
			if game.StartedAt != nil && game.StartedAt.After(endedAt) {
				endedAt = *game.StartedAt
			}
		}
		game.EndedAt = &endedAt
		game.SettlementUpdatedAt = &now
		// 时长散台时一次性落库，读侧直接取字段不再现算
		if game.StartedAt != nil {
			if d := int(game.EndedAt.Sub(*game.StartedAt).Minutes()); d > 0 {
				game.DurationMinutes = d
			}
		}
	case "expired":
		game.JoinExpiresAt = &now
		// Clear join expiry
	case "cancelled":
		game.JoinExpiresAt = &now
	}
	if err := s.DB.Save(&game).Error; err != nil {
		return nil, err
	}
	return &game, nil
}

// StartGameIfReady atomically activates a forming game once it has at least 2
// players and creates round 1. Concurrent joins race safely: only the request
// whose conditional update touches the row creates the round.
func (s *Store) StartGameIfReady(gameID int64) (bool, error) {
	started := false
	err := s.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.GamePlayer{}).Where("game_id = ?", gameID).Count(&count).Error; err != nil {
			return err
		}
		if count < 2 {
			return nil
		}
		now := time.Now()
		res := tx.Model(&model.Game{}).
			Where("id = ? AND status = ?", gameID, "forming").
			Updates(map[string]interface{}{"status": "active", "started_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil // already started by a concurrent request
		}
		round := model.Round{GameID: gameID, RoundNumber: 1, Status: "open"}
		if err := tx.Create(&round).Error; err != nil {
			return err
		}
		started = true
		return nil
	})
	return started, err
}

// HideGame hides an ended/expired/cancelled game from the user's history list.
// Idempotent: duplicates are treated as success.
func (s *Store) HideGame(userID, gameID int64) error {
	var n int64
	if err := s.DB.Model(&model.GameHidden{}).
		Where("game_id = ? AND user_id = ?", gameID, userID).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	return s.DB.Create(&model.GameHidden{GameID: gameID, UserID: userID}).Error
}

// DeleteGame physically removes a game and every trace of it (players, rounds,
// submissions, adjustments, props, swap requests, rank settlements, hidden rows).
// Only safe for games with no ledger —— 「无流水才能删房间」，有流水的台要走散台结算。
func (s *Store) DeleteGame(gameID int64) error {
	return s.Transaction(func(tx *gorm.DB) error {
		// Delete round submissions (via rounds)
		if err := tx.Where("round_id IN (SELECT id FROM rounds WHERE game_id = ?)", gameID).
			Delete(&model.RoundSubmission{}).Error; err != nil {
			return err
		}
		// Delete score adjustments
		if err := tx.Where("game_id = ?", gameID).Delete(&model.ScoreAdjustment{}).Error; err != nil {
			return err
		}
		// Delete rounds
		if err := tx.Where("game_id = ?", gameID).Delete(&model.Round{}).Error; err != nil {
			return err
		}
		// 道具事件 / 换位申请 / 排位结算：不删会留下指向已消失台子的孤儿行
		if err := tx.Where("game_id = ?", gameID).Delete(&model.PropEvent{}).Error; err != nil {
			return err
		}
		if err := tx.Where("game_id = ?", gameID).Delete(&model.SeatSwapRequest{}).Error; err != nil {
			return err
		}
		if err := tx.Where("game_id = ?", gameID).Delete(&model.RankSettlement{}).Error; err != nil {
			return err
		}
		// Delete game players
		if err := tx.Where("game_id = ?", gameID).Delete(&model.GamePlayer{}).Error; err != nil {
			return err
		}
		// Delete hidden records
		if err := tx.Where("game_id = ?", gameID).Delete(&model.GameHidden{}).Error; err != nil {
			return err
		}
		// Delete the game itself
		if err := tx.Delete(&model.Game{}, gameID).Error; err != nil {
			return err
		}
		return nil
	})
}

// GameHasLedger 判断牌局是否已经产生过流水：逐局记分提交（round_submissions）
// 或任何一笔转分/补退分（score_adjustments，含待确认）都算一笔账。
//
// 这是全项目「这个台有没有账」的唯一判据——取消开台、结束散台、离座、超时清理
// 都按它决定「能不能删房间」，口径必须一致，否则会出现「账还在房间没了」。
func (s *Store) GameHasLedger(gameID int64) (bool, error) {
	var adjCount int64
	if err := s.DB.Model(&model.ScoreAdjustment{}).Where("game_id = ?", gameID).Count(&adjCount).Error; err != nil {
		return false, err
	}
	if adjCount > 0 {
		return true, nil
	}
	var subCount int64
	if err := s.DB.Raw("SELECT COUNT(*) FROM round_submissions rs JOIN rounds r ON rs.round_id = r.id WHERE r.game_id = ?", gameID).
		Row().Scan(&subCount); err != nil {
		return false, err
	}
	return subCount > 0, nil
}

// DeleteGameIfNoLedger 无任何流水的牌局直接物理删除（不留僵尸台）。
// 返回是否真的删掉了：有流水时保持原样，由调用方走自己的兜底逻辑。
func (s *Store) DeleteGameIfNoLedger(gameID int64) (bool, error) {
	has, err := s.GameHasLedger(gameID)
	if err != nil || has {
		return false, err
	}
	return true, s.DeleteGame(gameID)
}

// PurgeLedgerlessTerminalGames 清理历史遗留：已取消 / 已散台 / 已失效但**没有任何流水**
// 的牌局一律物理删除。新路径已经「即时删」，这里只兜住改动前留下的僵尸台
// （启动扫一次 + 定时扫一次）。
func (s *Store) PurgeLedgerlessTerminalGames() (int, error) {
	var ids []int64
	if err := s.DB.Model(&model.Game{}).
		Where("status IN ?", []string{"cancelled", "expired", "ended"}).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	purged := 0
	for _, id := range ids {
		deleted, err := s.DeleteGameIfNoLedger(id)
		if err != nil {
			return purged, err
		}
		if deleted {
			purged++
		}
	}
	return purged, nil
}

// LockMembers marks a game's members as locked (PRD §2.1 rule 4).
func (s *Store) LockMembers(gameID int64) error {
	return s.DB.Model(&model.Game{}).Where("id = ?", gameID).
		Update("members_locked", true).Error
}

// InvalidateJoinExpiresAt clears the join expiry for a game.
func (s *Store) InvalidateJoinExpiresAt(gameID int64) error {
	return s.DB.Model(&model.Game{}).Where("id = ?", gameID).
		Update("join_expires_at", nil).Error
}

// UpdateSettlementTime updates the settlement_updated_at timestamp.
func (s *Store) UpdateSettlementTime(gameID int64) error {
	now := time.Now()
	return s.DB.Model(&model.Game{}).Where("id = ?", gameID).
		Update("settlement_updated_at", now).Error
}

// ===========================================================================
// Round operations
// ===========================================================================

// CreateRound creates a new round for a game with the given round number.
func (s *Store) CreateRound(gameID int64, roundNumber int) (*model.Round, error) {
	round := model.Round{
		GameID:      gameID,
		RoundNumber: roundNumber,
		Status:      "open",
	}
	if err := s.DB.Create(&round).Error; err != nil {
		// Unique constraint: round already exists (idempotent)
		var existing model.Round
		if err2 := s.DB.Where("game_id = ? AND round_number = ?", gameID, roundNumber).First(&existing).Error; err2 == nil {
			return &existing, nil
		}
		return nil, err
	}
	return &round, nil
}

// GetRound retrieves a round by ID.
func (s *Store) GetRound(roundID int64) (*model.Round, error) {
	var round model.Round
	if err := s.DB.First(&round, roundID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrNotFound
		}
		return nil, err
	}
	return &round, nil
}

// GetCurrentRound retrieves the latest round for a game.
func (s *Store) GetCurrentRound(gameID int64) (*model.Round, error) {
	var round model.Round
	if err := s.DB.Where("game_id = ?", gameID).Order("round_number DESC").First(&round).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil // no round yet
		}
		return nil, err
	}
	return &round, nil
}

// GetRoundScoreSummary 汇总指定局中各玩家的转分收支 net (game_player_id -> net score)。
func (s *Store) GetRoundScoreSummary(gameID, roundID int64) (map[int64]int, error) {
	summary := make(map[int64]int)
	if roundID <= 0 {
		return summary, nil
	}
	var adjs []model.ScoreAdjustment
	if err := s.DB.Where("game_id = ? AND round_id = ? AND status = 'accepted'", gameID, roundID).Find(&adjs).Error; err != nil {
		return nil, err
	}
	for _, adj := range adjs {
		summary[adj.FromPlayerID] -= adj.Amount
		if adj.AdjustmentType != "rake" {
			summary[adj.ToPlayerID] += adj.Amount
		}
	}
	return summary, nil
}

// GetOrCreateOpenRound 获取当前进行中（open）的局；若当前最新局已锁定或尚无局，自动创建并返回下一局 open
func (s *Store) GetOrCreateOpenRound(gameID int64) (*model.Round, error) {
	var round model.Round
	err := s.Transaction(func(tx *gorm.DB) error {
		var latest model.Round
		err := tx.Where("game_id = ?", gameID).Order("round_number DESC").First(&latest).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				r1 := model.Round{
					GameID:      gameID,
					RoundNumber: 1,
					Status:      "open",
				}
				if cErr := tx.Create(&r1).Error; cErr != nil {
					return cErr
				}
				round = r1
				return nil
			}
			return err
		}

		if latest.Status == "open" {
			round = latest
			return nil
		}

		// 最新局已锁定，创建下一局
		next := model.Round{
			GameID:      gameID,
			RoundNumber: latest.RoundNumber + 1,
			Status:      "open",
		}
		if cErr := tx.Create(&next).Error; cErr != nil {
			return cErr
		}
		round = next
		return nil
	})
	return &round, err
}

// DingLockRound 幂等拍钟锁局：
// 若传入的 roundNumber 小于当前最新局号，说明已由其他玩家抢先锁局，幂等返回 (roundNumber, latestRound.RoundNumber, true, nil)；
// 若相等且为 open，将本局置为 locked，返回 (roundNumber, roundNumber, false, nil)；
// ⚠️ 锁局后本局保持 locked 状态并保留本局收支展示，下一局在下一次转分给分时自动开启。
func (s *Store) DingLockRound(gameID int64, roundNumber int, userID int64) (int, int, bool, error) {
	var lockedRoundNum int
	var nextRoundNum int
	var alreadyLocked bool

	err := s.Transaction(func(tx *gorm.DB) error {
		// 验证用户是在座玩家
		var player model.GamePlayer
		if err := tx.Where("game_id = ? AND user_id = ? AND status = ?", gameID, userID, model.PlayerStatusActive).
			First(&player).Error; err != nil {
			return errs.ErrForbidden
		}

		var game model.Game
		if err := tx.Where("id = ?", gameID).First(&game).Error; err != nil {
			return errs.ErrNotFound
		}
		if game.Status != "active" {
			return errs.ErrGameNotActive
		}

		// 获取当前局
		var latestRound model.Round
		err := tx.Where("game_id = ?", gameID).Order("round_number DESC").First(&latestRound).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				// 兜底：若局不存在，创建第 1 局
				r1 := model.Round{GameID: gameID, RoundNumber: 1, Status: "open"}
				if cErr := tx.Create(&r1).Error; cErr != nil {
					return cErr
				}
				latestRound = r1
			} else {
				return err
			}
		}

		// 幂等判断：若当前最新局已经大于客户端传入的局号，说明该局已被其他玩家抢先锁定
		if latestRound.RoundNumber > roundNumber {
			lockedRoundNum = roundNumber
			nextRoundNum = latestRound.RoundNumber
			alreadyLocked = true
			return nil
		}

		// 若当前局等于传入局号
		if latestRound.RoundNumber == roundNumber {
			if latestRound.Status == "locked" || latestRound.Status == "ready_for_next" {
				// 本局已经处于锁定状态
				lockedRoundNum = roundNumber
				nextRoundNum = roundNumber
				alreadyLocked = true
				return nil
			}

			// 规则：不考虑流局，无积分记录不能锁局
			var adjCount int64
			if err := tx.Model(&model.ScoreAdjustment{}).
				Where("game_id = ? AND round_id = ? AND status = 'accepted'", gameID, latestRound.ID).
				Count(&adjCount).Error; err != nil {
				return err
			}
			var subCount int64
			if err := tx.Model(&model.RoundSubmission{}).
				Where("round_id = ?", latestRound.ID).
				Count(&subCount).Error; err != nil {
				return err
			}
			if adjCount == 0 && subCount == 0 {
				return errs.ErrNoRoundScores
			}

			// 锁定当前局
			now := time.Now()
			res := tx.Model(&model.Round{}).
				Where("id = ? AND status = ?", latestRound.ID, "open").
				Updates(map[string]interface{}{
					"status":    "locked",
					"locked_at": &now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				// 并发竞争：已被另一请求锁定
				alreadyLocked = true
				lockedRoundNum = roundNumber
				nextRoundNum = roundNumber
				return nil
			}

			// 锁局抽水规则：若开启了抽水且尚未抽满，找出本局净赢最高分（>0）的玩家进行抽水
			if game.Mode == model.GameModeRound && game.RakeTarget > 0 && game.RakeCollected < game.RakeTarget {
				roundScores := make(map[int64]int)
				var roundSubs []model.RoundSubmission
				if err := tx.Where("round_id = ?", latestRound.ID).Find(&roundSubs).Error; err != nil {
					return err
				}
				for _, sub := range roundSubs {
					roundScores[sub.GamePlayerID] += sub.Score
				}
				var roundAdjs []model.ScoreAdjustment
				if err := tx.Where("game_id = ? AND round_id = ? AND status = 'accepted'", gameID, latestRound.ID).Find(&roundAdjs).Error; err != nil {
					return err
				}
				for _, adj := range roundAdjs {
					if adj.AdjustmentType == "rake" {
						continue
					}
					roundScores[adj.FromPlayerID] -= adj.Amount
					roundScores[adj.ToPlayerID] += adj.Amount
				}

				maxScore := 0
				for _, sc := range roundScores {
					if sc > maxScore {
						maxScore = sc
					}
				}
				if maxScore > 0 {
					var winners []int64
					for pid, sc := range roundScores {
						if sc == maxScore {
							winners = append(winners, pid)
						}
					}
					sort.Slice(winners, func(i, j int) bool { return winners[i] < winners[j] })

					remaining := game.RakeTarget - game.RakeCollected
					rakePerRound := game.RakePerRound
					if rakePerRound <= 0 {
						rakePerRound = 2
					}
					effectiveBase := rakePerRound
					if effectiveBase > remaining {
						effectiveBase = remaining
					}
					k := len(winners)
					perWinner := (effectiveBase + k - 1) / k
					// 若处于尾局且多人并列向上取整会超出剩余额度，且 remaining >= k，则按 remaining / k 取整保证每人抽分一致且不超额
					if perWinner*k > remaining && remaining >= k {
						perWinner = remaining / k
					}

					roundRakeTotal := 0
					rID := latestRound.ID
					reason := fmt.Sprintf("第%d局抽水", roundNumber)
					for _, wid := range winners {
						amt := perWinner
						if roundRakeTotal+amt > remaining {
							amt = remaining - roundRakeTotal
						}
						if amt <= 0 {
							break
						}
						rakeAdj := model.ScoreAdjustment{
							GameID:         gameID,
							RoundID:        rID,
							AdjustmentType: "rake",
							FromPlayerID:   wid,
							ToPlayerID:     wid, // 自指以满足外键约束，聚合时仅扣减 FromPlayerID
							Amount:         amt,
							Reason:         reason,
							ProposedBy:     wid,
							RequestID:      fmt.Sprintf("rake-r%d-p%d", roundNumber, wid),
							Status:         "accepted",
							ExpiresAt:      now,
							ResolvedAt:     &now,
						}
						if err := tx.Create(&rakeAdj).Error; err != nil {
							return err
						}
						roundRakeTotal += amt
					}

					if roundRakeTotal > 0 {
						if err := tx.Model(&model.Round{}).Where("id = ?", latestRound.ID).Update("rake_amount", roundRakeTotal).Error; err != nil {
							return err
						}
						newCollected := game.RakeCollected + roundRakeTotal
						if newCollected > game.RakeTarget {
							newCollected = game.RakeTarget
						}
						if err := tx.Model(&model.Game{}).Where("id = ?", gameID).Update("rake_collected", newCollected).Error; err != nil {
							return err
						}
					}
				}
			}

			// 首局锁局后锁定成员快照
			if roundNumber == 1 && !game.MembersLocked {
				_ = tx.Model(&model.Game{}).Where("id = ?", gameID).Update("members_locked", true).Error
			}

			lockedRoundNum = roundNumber
			nextRoundNum = roundNumber
			alreadyLocked = false
			return nil
		}

		lockedRoundNum = latestRound.RoundNumber
		nextRoundNum = latestRound.RoundNumber
		alreadyLocked = true
		return nil
	})

	return lockedRoundNum, nextRoundNum, alreadyLocked, err
}

// roundManualSplit：局边界由玩家手动「开下一局」标记，不做时间/总和自动推断
// （转分恒为 0 和、延迟补记都属同一局，数据无法还原意图）。

// GetRoundsByGameID returns all rounds for a game, ordered by round number.

// gameAutoCleanAfter：进行中牌局的 5 小时超时阈值（两类情况共用）
const gameAutoCleanAfter = 5 * time.Hour

// AutoExpireStaleGame 进行中牌局的 5 小时超时处理：
//  1. 没记过账的废弃空台 → 物理删除（同取消开台语义），以开局/创建时间起算
//  2. 有记账 → 以**最新记账时间**起算，5 小时后自动散台结算（数据保留，进入结算页）
//
// 返回 (expired bool, cleaned bool, err)。
func (s *Store) AutoExpireStaleGame(gameID int64) (bool, bool, error) {
	game, err := s.GetGame(gameID)
	if err != nil || game.Status != "active" {
		return false, false, err
	}

	// 最新记账时间：转分 created_at / 逐局提交 updated_at，各取最新一条（gorm 扫描，MySQL/SQLite 通用）
	var lastEntry time.Time
	var lastAdj model.ScoreAdjustment
	if err := s.DB.Where("game_id = ?", game.ID).
		Order("created_at DESC").First(&lastAdj).Error; err == nil {
		lastEntry = lastAdj.CreatedAt
	}
	var lastSub model.RoundSubmission
	if err := s.DB.Table("round_submissions").
		Joins("JOIN rounds r ON round_submissions.round_id = r.id").
		Where("r.game_id = ?", game.ID).
		Order("round_submissions.updated_at DESC").
		First(&lastSub).Error; err == nil && lastSub.UpdatedAt.After(lastEntry) {
		lastEntry = lastSub.UpdatedAt
	}

	hasLedger, err := s.GameHasLedger(game.ID)
	if err != nil {
		return false, false, err
	}

	if !hasLedger {
		// 情况 1：废弃空台 → 物理删除（同取消开台语义），以开局/创建时间起算
		last := game.CreatedAt
		if game.StartedAt != nil && game.StartedAt.After(last) {
			last = *game.StartedAt
		}
		if time.Since(last) < gameAutoCleanAfter {
			return false, false, nil
		}
		if err := s.DeleteGame(gameID); err != nil {
			return false, false, err
		}
		return true, true, nil
	}

	// 情况 2：有记账 → 最新记账时间起算 5 小时 → 自动散台结算
	last := game.CreatedAt
	if lastEntry.After(last) {
		last = lastEntry
	}
	if time.Since(last) < gameAutoCleanAfter {
		return false, false, nil
	}
	now := time.Now()
	// 自动散台的 ended_at 按「最后一笔账」时间计（真实收牌时刻），而不是扫描触发时刻：
	// 记录页时长 = ended_at - started_at、完结时间展示都以它为准，
	// 否则会被 5 小时空窗拉长。settlement_updated_at 仍记实际结算时刻。
	endedAt := last
	duration := 0
	if game.StartedAt != nil {
		if game.StartedAt.After(endedAt) {
			endedAt = *game.StartedAt
		}
		if d := int(endedAt.Sub(*game.StartedAt).Minutes()); d > 0 {
			duration = d
		}
	}
	res := s.DB.Model(&model.Game{}).Where("id = ? AND status = ?", gameID, "active").
		Updates(map[string]interface{}{
			"status":                "ended",
			"ended_at":              endedAt,
			"settlement_updated_at": now,
			"duration_minutes":      duration,
		})
	if res.Error != nil {
		return false, false, res.Error
	}
	if res.RowsAffected == 0 {
		return false, false, nil // 已被其他请求结算
	}
	_ = s.InvalidateJoinExpiresAt(gameID)
	_ = s.SettleGameRank(gameID)
	return true, false, nil
}

// AutoExpireStaleGames 扫描全部进行中牌局执行 5 小时超时处理，返回 (自动结算数, 清理删除数)
func (s *Store) AutoExpireStaleGames() (int, int, error) {
	var ids []int64
	if err := s.DB.Model(&model.Game{}).Where("status = ?", "active").Pluck("id", &ids).Error; err != nil {
		return 0, 0, err
	}
	settled, cleaned := 0, 0
	for _, id := range ids {
		expired, wasCleaned, err := s.AutoExpireStaleGame(id)
		if err != nil {
			return settled, cleaned, err
		}
		if expired && wasCleaned {
			cleaned++
		} else if expired {
			settled++
		}
	}
	return settled, cleaned, nil
}

func (s *Store) GetRoundsByGameID(gameID int64) ([]model.Round, error) {
	var rounds []model.Round
	if err := s.DB.Where("game_id = ?", gameID).Order("round_number ASC").Find(&rounds).Error; err != nil {
		return nil, err
	}
	return rounds, nil
}

// UpdateRoundStatus updates a round's status.
func (s *Store) UpdateRoundStatus(roundID int64, expectedStatus, newStatus string) (*model.Round, error) {
	var round model.Round
	if err := s.DB.First(&round, roundID).Error; err != nil {
		return nil, errs.ErrNotFound
	}
	if round.Status != expectedStatus {
		return nil, errs.New("ROUND_STATE_CHANGED", "局状态已变更", errs.ActionRefreshGame)
	}
	now := time.Now()
	updates := map[string]interface{}{"status": newStatus}
	switch newStatus {
	case "review":
		updates["review_started_at"] = now
	case "ready_for_next":
		updates["locked_at"] = now
	}
	if err := s.DB.Model(&model.Round{}).Where("id = ? AND status = ?", roundID, expectedStatus).
		Updates(updates).Error; err != nil {
		return nil, err
	}
	round.Status = newStatus
	return &round, nil
}

// CountLockedRounds returns the number of completed (ready_for_next / locked) rounds.
func (s *Store) CountLockedRounds(gameID int64) (int, error) {
	var count int64
	err := s.DB.Model(&model.Round{}).Where("game_id = ? AND status IN ('ready_for_next', 'locked')", gameID).
		Count(&count).Error
	return int(count), err
}

// ===========================================================================
// Submission operations
// ===========================================================================

// UpsertSubmission creates or updates a player's score submission for a round.
// PRD §2.3: each player can only submit their own score, lock before modifying.
func (s *Store) UpsertSubmission(roundID, gamePlayerID int64, score int, requestID string) (*model.RoundSubmission, error) {
	var sub model.RoundSubmission
	err := s.DB.Where("round_id = ? AND game_player_id = ?", roundID, gamePlayerID).First(&sub).Error
	if err == nil {
		// Update existing submission
		sub.Score = score
		sub.RequestID = requestID
		if err := s.DB.Save(&sub).Error; err != nil {
			return nil, err
		}
		return &sub, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	sub = model.RoundSubmission{
		RoundID:      roundID,
		GamePlayerID: gamePlayerID,
		Score:        score,
		RequestID:    requestID,
	}
	if err := s.DB.Create(&sub).Error; err != nil {
		return nil, err
	}
	return &sub, nil
}

// GetSubmissions returns all submissions for a round.
func (s *Store) GetSubmissions(roundID int64) ([]model.RoundSubmission, error) {
	var subs []model.RoundSubmission
	if err := s.DB.Where("round_id = ?", roundID).Find(&subs).Error; err != nil {
		return nil, err
	}
	return subs, nil
}

// GetSubmission retrieves a specific player's submission for a round.
func (s *Store) GetSubmission(roundID, gamePlayerID int64) (*model.RoundSubmission, error) {
	var sub model.RoundSubmission
	if err := s.DB.Where("round_id = ? AND game_player_id = ?", roundID, gamePlayerID).First(&sub).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil // not submitted yet
		}
		return nil, err
	}
	return &sub, nil
}

// ===========================================================================
// Score adjustment operations (PRD §3.2)
// ===========================================================================

// CreateAdjustment creates a new pending score adjustment.
func (s *Store) CreateAdjustment(adj *model.ScoreAdjustment) error {
	if err := s.DB.Create(adj).Error; err != nil {
		// Idempotent: check if already exists
		var existing model.ScoreAdjustment
		if err2 := s.DB.Where("game_id = ? AND request_id = ?", adj.GameID, adj.RequestID).First(&existing).Error; err2 == nil {
			*adj = existing
			return nil
		}
		return err
	}
	return nil
}

// GetAdjustment retrieves an adjustment by ID.
func (s *Store) GetAdjustment(adjustmentID int64) (*model.ScoreAdjustment, error) {
	var adj model.ScoreAdjustment
	if err := s.DB.First(&adj, adjustmentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrNotFound
		}
		return nil, err
	}
	return &adj, nil
}

// GetAdjustmentsByGameID returns all adjustments for a game.
func (s *Store) GetAdjustmentsByGameID(gameID int64) ([]model.ScoreAdjustment, error) {
	var adjs []model.ScoreAdjustment
	if err := s.DB.Where("game_id = ?", gameID).Order("created_at DESC").Find(&adjs).Error; err != nil {
		return nil, err
	}
	return adjs, nil
}

// GetAcceptedAdjustments returns all accepted adjustments for a game.
func (s *Store) GetAcceptedAdjustments(gameID int64) ([]model.ScoreAdjustment, error) {
	var adjs []model.ScoreAdjustment
	if err := s.DB.Where("game_id = ? AND status = ?", gameID, "accepted").Find(&adjs).Error; err != nil {
		return nil, err
	}
	return adjs, nil
}

// RevokeAdjustment 在锁局模式下，允许发起人在本局未锁定前撤回自己的普通转分（软撤回 status -> revoked）。
// 自由模式、已锁局、已散台、茶水费或非发起人操作一律拦截；重复撤回幂等返回 alreadyRevoked=true。
func (s *Store) RevokeAdjustment(gameID, adjustmentID, playerID, userID int64) (*model.ScoreAdjustment, bool, error) {
	var out *model.ScoreAdjustment
	var alreadyRevoked bool

	err := s.Transaction(func(tx *gorm.DB) error {
		var game model.Game
		if err := tx.First(&game, gameID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errs.ErrNotFound
			}
			return err
		}
		if game.Status != "active" {
			return errs.ErrGameEnded
		}
		if game.Mode != model.GameModeRound {
			return errs.New("REVOKE_NOT_ALLOWED", "自由模式不支持撤回，请由对方转回", errs.ActionBackToRoom)
		}

		var adj model.ScoreAdjustment
		if err := tx.Where("id = ? AND game_id = ?", adjustmentID, gameID).First(&adj).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errs.ErrNotFound
			}
			return err
		}
		if adj.FromPlayerID != playerID {
			return errs.New("FORBIDDEN", "仅发起人可撤回自己的转分", errs.ActionBackToRoom)
		}
		if adj.AdjustmentType == "rake" {
			return errs.New("REVOKE_NOT_ALLOWED", "茶水费记录不可撤回", errs.ActionBackToRoom)
		}
		if adj.Status == "revoked" {
			out = &adj
			alreadyRevoked = true
			return nil
		}
		if adj.Status != "accepted" {
			return errs.New("INVALID_STATUS", "当前状态不可撤回", errs.ActionRefreshGame)
		}

		if adj.RoundID <= 0 {
			return errs.New("ROUND_LOCKED", "该笔记录未关联未锁定局，无法撤回", errs.ActionRefreshGame)
		}
		var round model.Round
		if err := tx.Where("id = ? AND game_id = ?", adj.RoundID, gameID).First(&round).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errs.ErrNotFound
			}
			return err
		}
		if round.Status != "open" {
			return errs.New("ROUND_LOCKED", "本局已锁定，无法撤回该笔转分", errs.ActionRefreshGame)
		}

		now := time.Now()
		res := tx.Model(&model.ScoreAdjustment{}).
			Where("id = ? AND status = ?", adj.ID, "accepted").
			Updates(map[string]interface{}{
				"status":      "revoked",
				"resolved_at": &now,
				"resolved_by": &userID,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			alreadyRevoked = true
		}
		adj.Status = "revoked"
		adj.ResolvedAt = &now
		adj.ResolvedBy = &userID
		out = &adj
		return nil
	})
	return out, alreadyRevoked, err
}

// ===========================================================================
// Settlement aggregation (PRD §7.3)
// ===========================================================================

// PlayerTotal represents one player's final score and rank in a game.
type PlayerTotal struct {
	PlayerID    int64  `json:"player_id"`
	UserID      int64  `json:"user_id"`
	Nickname    string `json:"nickname"`
	AvatarURL   string `json:"avatar_url"`
	TotalScore  int64  `json:"total_score"`
	Rank        int    `json:"rank"`
	Adjustments int    `json:"adjustments"`
}

// PlayerStanding represents one player's round-by-round score.
type RoundScore struct {
	RoundNumber int   `json:"round_number"`
	RoundID     int64 `json:"round_id"`
	Score       int   `json:"score"`
}

// AggregateSettlement computes final scores by aggregating locked round
// submissions plus accepted adjustments (PRD §7.3).
func (s *Store) AggregateSettlement(gameID int64) ([]PlayerTotal, int, error) {
	players, err := s.GetGamePlayers(gameID)
	if err != nil {
		return nil, 0, err
	}
	rounds, err := s.GetRoundsByGameID(gameID)
	if err != nil {
		return nil, 0, err
	}

	// Collect locked round IDs
	var lockedRoundIDs []int64
	for _, r := range rounds {
		if r.Status == "ready_for_next" || r.Status == "locked" {
			lockedRoundIDs = append(lockedRoundIDs, r.ID)
		}
	}

	// Get all submissions for locked rounds
	var allSubs []model.RoundSubmission
	if len(lockedRoundIDs) > 0 {
		if err := s.DB.Where("round_id IN ?", lockedRoundIDs).Find(&allSubs).Error; err != nil {
			return nil, 0, err
		}
	}

	// Sum scores per player
	totals := make(map[int64]int64) // game_player_id -> total
	for _, sub := range allSubs {
		totals[sub.GamePlayerID] += int64(sub.Score)
	}

	// Get accepted adjustments
	adjs, err := s.GetAcceptedAdjustments(gameID)
	if err != nil {
		return nil, 0, err
	}

	// Apply adjustments (PRD §7.3: from -amount, to +amount)
	adjCounts := make(map[int64]int)
	for _, adj := range adjs {
		totals[adj.FromPlayerID] -= int64(adj.Amount)
		adjCounts[adj.FromPlayerID]++
		if adj.AdjustmentType != "rake" {
			totals[adj.ToPlayerID] += int64(adj.Amount)
			adjCounts[adj.ToPlayerID]++
		}
	}

	// Build result
	result := make([]PlayerTotal, 0, len(players))
	for _, p := range players {
		var avatarURL string
		if u, err := s.GetUserByID(p.UserID); err == nil {
			avatarURL = u.AvatarURL
		}
		result = append(result, PlayerTotal{
			PlayerID:    p.ID,
			UserID:      p.UserID,
			Nickname:    p.NicknameSnapshot,
			AvatarURL:   avatarURL,
			TotalScore:  totals[p.ID],
			Adjustments: adjCounts[p.ID],
		})
	}

	// Rank: sort by score descending, equal scores share rank
	sortPlayerTotals(result)

	totalAdjustments := len(adjs)
	return result, totalAdjustments, nil
}

// sortPlayerTotals sorts by TotalScore descending and assigns competition ranks.
func sortPlayerTotals(result []PlayerTotal) {
	// Insertion sort by score desc
	for i := 1; i < len(result); i++ {
		for j := i; j > 0 && result[j].TotalScore > result[j-1].TotalScore; j-- {
			result[j], result[j-1] = result[j-1], result[j]
		}
	}
	// Assign ranks
	for i := range result {
		if i == 0 || result[i].TotalScore != result[i-1].TotalScore {
			result[i].Rank = i + 1
		} else {
			result[i].Rank = result[i-1].Rank
		}
	}
}

// ===========================================================================
// Leaderboard and personal stats (PRD §1.4 P1 雀友榜)
// ===========================================================================

// LeaderboardEntry is one user's aggregate performance inside the viewer's
// 雀友圈（同过台的玩家）.
type LeaderboardEntry struct {
	UserID     int64    `json:"user_id"`
	Nickname   string   `json:"nickname"`
	AvatarURL  string   `json:"avatar_url"`
	Games      int      `json:"games"`
	Wins       int      `json:"wins"`
	Draws      int      `json:"draws"` // 单场终局净分为 0 的场次数
	Top3       int      `json:"top3"`
	TotalScore int64    `json:"total_score"` // 窗口内净胜分
	WinRate    float64  `json:"win_rate"`
	Top3Rate   float64  `json:"top3_rate"`
	AvgRank    float64  `json:"avg_rank"`
	BestStreak int      `json:"best_streak"` // 窗口内最高连胜（连续第1名）
	BestScore  int      `json:"best_score"`  // 窗口内单场最高分
	Tags       []string `json:"tags"`        // 规则标签：连胜王/今晚手气王/稳如泰山/大翻盘赢家/常客/铁脚/雀神
	IsSelf     bool     `json:"is_self"`
	InGame     bool     `json:"in_game"`    // 当前已在 forming/active 牌局落座（已在位）
	Qualified  bool     `json:"qualified"`  // 完成局数达到门槛，进入正式榜单
	TierName   string   `json:"tier_name"`  // 排位段位全名
	TierIndex  int      `json:"tier_index"` // 段位序号 1~6（前端映射段位图标）
	TierShort  string   `json:"tier_short"`
	Grade      string   `json:"grade"`
	Stars      int      `json:"stars"`      // 段内星级
	RankStars  int      `json:"rank_stars"` // 排位累计星（排位榜排序用）
	IsPeak     bool     `json:"is_peak"`    // 是否已晋圣（至尊·最强雀圣）
}

// TrendPoint is one ended game's final score for the personal trend chart.
type TrendPoint struct {
	GameID  int64  `json:"game_id"`
	Name    string `json:"name"`
	Total   int64  `json:"total"`
	EndedAt string `json:"ended_at"`
}

// UserStats is the personal performance summary with per-game trend.
type UserStats struct {
	Games      int          `json:"games"`
	Wins       int          `json:"wins"`
	Draws      int          `json:"draws"` // 单场终局净分为 0 的场次数
	Top3       int          `json:"top3"`
	WinRate    float64      `json:"win_rate"`
	Top3Rate   float64      `json:"top3_rate"`
	AvgRank    float64      `json:"avg_rank"`
	BestScore  int64        `json:"best_score"`
	AvgScore   float64      `json:"avg_score"`   // 平均每场净得分（总净积分/场次）
	RecentWins int          `json:"recent_wins"` // 最近 7 场的胜场数（与胜率同口径：第 1 名且净分 > 0）
	TotalScore int64        `json:"total_score"` // 净胜分（正负均返回）
	MonthGames int          `json:"month_games"` // 本月活跃场次（按 ended_at 所在自然月）
	Trend      []TrendPoint `json:"trend"`
}

// GetLeaderboard aggregates ended games in the last `days` days across the
// viewer's co-play games（days<=0 表示不限时间）。同台切磋满 minGames 场才可入榜，
// 最多返回 20 人。标签规则（PRD §3.6.6 v1.3）：
//   - 雀神：累计胜场 ≥ 100；           - 连胜王：最高连胜 ≥ 4；
//   - 大翻盘赢家：单场流水 ≥2/3 时点为负且终局为正；
//   - 今晚手气王：单场期间最高积分记录 ≥ 300；
//   - 稳如泰山：任一单场终局记分为 0；
//   - 常客：≥ 20 场；                   - 铁脚：≥ 200 场。
//
// GetLeaderboard 雀友榜（积分榜/段位榜同口径）：
//   - 入榜资格：统计窗口内与「我」同过 4 人台的雀友（含自己）；
//   - 统计口径：这些雀友在窗口内的「所有」4 人局——不只计和我一起打的场次。
func (s *Store) GetLeaderboard(userID int64, days, minGames int) ([]LeaderboardEntry, error) {
	const fourPlayerGames = "id IN (SELECT game_id FROM game_players GROUP BY game_id HAVING COUNT(*) = 4)"

	// 第一步：窗口内我参与过的 4 人局（排除我已删除的）→ 同台雀友集合（含自己）
	myGamesQuery := s.DB.Model(&model.Game{}).
		Where("status = 'ended' AND ended_at IS NOT NULL AND "+fourPlayerGames+
			" AND id IN (SELECT game_id FROM game_players WHERE user_id = ?)"+
			" AND id NOT IN (SELECT game_id FROM game_hiddens WHERE user_id = ?)", userID, userID)
	if days > 0 {
		myGamesQuery = myGamesQuery.Where("ended_at >= ?", time.Now().AddDate(0, 0, -days))
	}
	var myGameIDs []int64
	if err := myGamesQuery.Pluck("id", &myGameIDs).Error; err != nil {
		return nil, err
	}
	if len(myGameIDs) == 0 {
		return []LeaderboardEntry{}, nil // 窗口内没打过满4人同台局 → 空榜
	}
	var peerIDs []int64
	if err := s.DB.Model(&model.GamePlayer{}).
		Where("game_id IN ?", myGameIDs).
		Distinct().Pluck("user_id", &peerIDs).Error; err != nil {
		return nil, err
	}
	peerSet := make(map[int64]bool, len(peerIDs))
	for _, uid := range peerIDs {
		peerSet[uid] = true
	}

	// 第二步：这些雀友在窗口内的所有 4 人局（不限是否与我同台）
	query := s.DB.Where(
		"status = 'ended' AND ended_at IS NOT NULL AND "+fourPlayerGames+
			" AND id IN (SELECT game_id FROM game_players WHERE user_id IN ?)", peerIDs)
	if days > 0 {
		query = query.Where("ended_at >= ?", time.Now().AddDate(0, 0, -days))
	}
	var games []model.Game
	if err := query.Order("ended_at ASC").Find(&games).Error; err != nil {
		return nil, err
	}

	// 删除（软隐藏）的局 per-user 排除：A 删的场不计入 A 的战绩，不影响 B
	type hiddenPairRow struct {
		GameID int64
		UserID int64
	}
	var hiddenRows []hiddenPairRow
	if err := s.DB.Table("game_hiddens").
		Where("user_id IN ?", peerIDs).
		Scan(&hiddenRows).Error; err != nil {
		return nil, err
	}
	hiddenPair := map[int64]map[int64]bool{} // user_id -> game_id set
	for _, h := range hiddenRows {
		if hiddenPair[h.UserID] == nil {
			hiddenPair[h.UserID] = map[int64]bool{}
		}
		hiddenPair[h.UserID][h.GameID] = true
	}

	type acc struct {
		games, wins, draws, top3, rankSum int
		netSum                            int64
		bestStreak, curStreak             int
		bestScore                         int
		inGameMax                         int
		anyFinalZero, comeback            bool
		nick, avatar                      string
	}
	accs := map[int64]*acc{}
	nick := map[int64]string{}
	gpUser := map[int64]int64{} // game_player_id -> user_id（逐场更新）

	for _, g := range games {
		totals, _, err := s.AggregateSettlement(g.ID)
		if err != nil {
			continue
		}
		for _, pt := range totals {
			if hiddenPair[pt.UserID] != nil && hiddenPair[pt.UserID][g.ID] {
				continue // 该玩家删除了这场：不计入其个人战绩
			}
			a := accs[pt.UserID]
			if a == nil {
				a = &acc{}
				accs[pt.UserID] = a
			}
			a.games++
			a.rankSum += pt.Rank
			a.netSum += pt.TotalScore
			// 胜场 = 单场第 1 名且净分 > 0（全场 0 分按平场计，不算胜）
			if pt.Rank == 1 && pt.TotalScore > 0 {
				a.wins++
				a.curStreak++
				if a.curStreak > a.bestStreak {
					a.bestStreak = a.curStreak
				}
			} else {
				a.curStreak = 0
			}
			if int(pt.TotalScore) > a.bestScore {
				a.bestScore = int(pt.TotalScore)
			}
			if pt.TotalScore == 0 {
				a.draws++
				a.anyFinalZero = true
			}
			nick[pt.UserID] = pt.Nickname
			gpUser[pt.PlayerID] = pt.UserID
		}

		// 逐局累计时间线（PRD §3.6.6 v1.3）：
		//   大翻盘赢家：≥ 2/3 时点累计为负且终局记分为正
		//   今晚手气王：单场期间最高积分记录 ≥ 300
		cums, err := s.GetGameRoundScores(g.ID)
		if err == nil {
			for gpID, seq := range cums {
				uid, ok := gpUser[gpID]
				if !ok || len(seq) == 0 {
					continue
				}
				if hiddenPair[uid] != nil && hiddenPair[uid][g.ID] {
					continue // 已删除的局不计标签（此时 accs[uid] 可能不存在，必须跳过）
				}
				a := accs[uid]
				if a == nil {
					continue
				}
				finalV := seq[len(seq)-1]
				neg, maxV := 0, seq[0]
				for _, v := range seq {
					if v < 0 {
						neg++
					}
					if v > maxV {
						maxV = v
					}
				}
				if int(maxV) > a.inGameMax {
					a.inGameMax = int(maxV)
				}
				if finalV > 0 && neg*3 >= len(seq)*2 {
					a.comeback = true
				}
			}
		}
	}

	entries := make([]LeaderboardEntry, 0, len(accs))
	for uid, a := range accs {
		if !peerSet[uid] {
			continue // 只显示与我同过台的雀友（peer 和外人打的局会带进无关玩家）
		}
		if a.games < minGames {
			continue // 同台切磋 ≥ minGames 场才可入榜
		}
		if a.nick == "" {
			if u, err := s.GetUserByID(uid); err == nil {
				a.nick = u.Nickname
			}
		}
		var avatarURL string
		if u, err := s.GetUserByID(uid); err == nil {
			avatarURL = u.AvatarURL
		}
		e := LeaderboardEntry{
			UserID:    uid,
			Nickname:  a.nick,
			AvatarURL: avatarURL,
			Games:     a.games,
			Wins:      a.wins,
			Draws:     a.draws,
			Top3:      a.top3,
			IsSelf:    uid == userID,
			Qualified: true,
		}
		if a.games > 0 {
			e.WinRate = round2(float64(a.wins) / float64(a.games) * 100)
			e.Top3Rate = round2(float64(a.top3) / float64(a.games) * 100)
			e.AvgRank = round2(float64(a.rankSum) / float64(a.games))
		}
		e.BestStreak = a.bestStreak
		e.BestScore = a.bestScore
		e.TotalScore = a.netSum

		// 标签规则（PRD §3.6.6 v1.3，与成就徽章同口径）
		tags := []string{}
		if a.bestStreak >= 4 {
			tags = append(tags, "连胜王")
		}
		if a.inGameMax >= 300 {
			tags = append(tags, "今晚手气王")
		}
		if a.anyFinalZero {
			tags = append(tags, "稳如泰山")
		}
		if a.comeback {
			tags = append(tags, "大翻盘赢家")
		}
		if a.games >= 200 {
			tags = append(tags, "铁脚")
		} else if a.games >= 20 {
			tags = append(tags, "常客")
		}
		if a.wins >= 100 {
			tags = append(tags, "雀神")
		}
		e.Tags = tags

		if u, err := s.GetUserByID(uid); err == nil {
			info := rank.InfoFromStars(u.RankStars)
			e.TierName = info.TierName
			e.TierIndex = info.TierIndex
			e.TierShort = info.TierShort
			e.Grade = info.Grade
			e.Stars = info.StarsInTier
			e.RankStars = u.RankStars
			e.IsPeak = info.IsPeak
		}
		entries = append(entries, e)
	}

	// 积分榜按净胜分排名：分高者列前，同分依次比胜率、场次
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].TotalScore != entries[j].TotalScore {
			return entries[i].TotalScore > entries[j].TotalScore
		}
		if entries[i].WinRate != entries[j].WinRate {
			return entries[i].WinRate > entries[j].WinRate
		}
		return entries[i].Games > entries[j].Games
	})
	if len(entries) > 20 {
		entries = entries[:20] // 只显示前 20
	}

	// 在位状态：当前已在 forming/active 牌局落座的用户 → 已在位（不可约）
	inGame := map[int64]bool{}
	var seatedIDs []int64
	if err := s.DB.Raw("SELECT DISTINCT gp.user_id FROM game_players gp JOIN games g ON g.id = gp.game_id WHERE g.status IN ('forming', 'active')").
		Scan(&seatedIDs).Error; err == nil {
		for _, uid := range seatedIDs {
			inGame[uid] = true
		}
	}
	for i := range entries {
		entries[i].InGame = inGame[entries[i].UserID]
	}
	return entries, nil
}

// GetGameRoundScores 一场牌局中各玩家按已锁定局顺序的累计得分序列。
func (s *Store) GetGameRoundScores(gameID int64) (map[int64][]int64, error) {
	var rows []struct {
		GamePlayerID int64
		Score        int
	}
	err := s.DB.Table("round_submissions rs").
		Select("rs.game_player_id AS game_player_id, rs.score AS score").
		Joins("JOIN rounds r ON r.id = rs.round_id").
		Where("r.game_id = ? AND r.status IN ('ready_for_next', 'locked')", gameID).
		Order("r.round_number ASC, rs.id ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	seq := map[int64][]int64{}
	cum := map[int64]int64{}
	for _, row := range rows {
		cum[row.GamePlayerID] += int64(row.Score)
		seq[row.GamePlayerID] = append(seq[row.GamePlayerID], cum[row.GamePlayerID])
	}
	return seq, nil
}

func absI64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// ---------- 成就徽章（PRD §3.6.6 v1.3） ----------

// 徽章阈值
const (
	badgeGodWins      = 100 // 雀神：累计胜场
	badgeStreakWins   = 4   // 连胜王：最高连胜
	badgeLuckyPeak    = 300 // 今晚手气王：单场期间最高积分记录
	badgeRegularGames = 20  // 常客：累计参与
	badgeIronLegGames = 200 // 铁脚：累计参与
)

// BadgeInfo 是一枚成就徽章的计算结果。
type BadgeInfo struct {
	Code     string `json:"code"`     // 标识：mahjong_god / streak_fire / big_comeback / lucky_king / stable_mountain / regular / iron_leg
	Name     string `json:"name"`     // 展示名
	Desc     string `json:"desc"`     // 达成条件说明
	Unlocked bool   `json:"unlocked"` // 是否已点亮
	Current  int    `json:"current"`  // 当前进度
	Target   int    `json:"target"`   // 目标值
}

// UserBadges 是用户全部成就徽章汇总。
type UserBadges struct {
	Badges        []BadgeInfo `json:"badges"`
	UnlockedCount int         `json:"unlocked_count"`
	Total         int         `json:"total"`
}

// GetUserBadges 基于全部已结束牌局计算用户的 7 枚成就徽章。
// 规则必须可解释（PRD）：数据不足时徽章保持未点亮并返回进度。
func (s *Store) GetUserBadges(userID int64) (*UserBadges, error) {
	var games []model.Game
	err := s.DB.Where(
		"status = 'ended' AND ended_at IS NOT NULL AND id IN "+
			"(SELECT game_id FROM game_players WHERE user_id = ?) "+
			// 排除用户已删除（软隐藏）的牌局：删了记录就不该再计入战绩/徽章
			"AND id NOT IN (SELECT game_id FROM game_hiddens WHERE user_id = ?)", userID, userID).
		Order("ended_at ASC").Find(&games).Error
	if err != nil {
		return nil, err
	}

	wins, bestStreak, curStreak, gamesCount := 0, 0, 0, 0
	comeback, lucky, steady := false, false, false

	for _, g := range games {
		totals, _, err := s.AggregateSettlement(g.ID)
		if err != nil {
			continue
		}
		var mine *PlayerTotal
		for i := range totals {
			if totals[i].UserID == userID {
				mine = &totals[i]
			}
		}
		if mine == nil {
			continue
		}
		gamesCount++
		// 胜场口径与积分榜 / 我的页胜率保持一致：单场第 1 名且净分 > 0；
		// 净分为 0 的平场（四人全 0 结算也会排出第 1 名）不计入胜场与连胜
		if mine.Rank == 1 && mine.TotalScore > 0 {
			wins++
			curStreak++
			if curStreak > bestStreak {
				bestStreak = curStreak
			}
		} else {
			curStreak = 0
		}
		// 稳如泰山：单场结束时记分为 0
		if mine.TotalScore == 0 {
			steady = true
		}
		// 逐局流水时间线：大翻盘赢家 / 今晚手气王
		if cums, err := s.GetGameRoundScores(g.ID); err == nil {
			if seq := cums[mine.PlayerID]; len(seq) > 0 {
				neg, maxV := 0, seq[0]
				for _, v := range seq {
					if v < 0 {
						neg++
					}
					if v > maxV {
						maxV = v
					}
				}
				// 大翻盘赢家：≥ 2/3 时点为负且终局记分为正（终局以含补退分的结算总分为准）
				if mine.TotalScore > 0 && neg*3 >= len(seq)*2 {
					comeback = true
				}
				// 今晚手气王：期间最高积分记录 ≥ 300
				if maxV >= badgeLuckyPeak {
					lucky = true
				}
			}
		}
	}

	badges := []BadgeInfo{
		{Code: "mahjong_god", Name: "雀神", Desc: "累计胜场 ≥ 100 场", Unlocked: wins >= badgeGodWins, Current: wins, Target: badgeGodWins},
		{Code: "streak_fire", Name: "连胜王", Desc: "连胜 ≥ 4 场", Unlocked: bestStreak >= badgeStreakWins, Current: bestStreak, Target: badgeStreakWins},
		{Code: "big_comeback", Name: "大翻盘赢家", Desc: "单场 ≥ 2/3 时间负分且终局记分为正", Unlocked: comeback, Current: boolToInt(comeback), Target: 1},
		{Code: "lucky_king", Name: "今晚手气王", Desc: "单场期间最高积分记录 ≥ 300 分", Unlocked: lucky, Current: boolToInt(lucky), Target: 1},
		{Code: "stable_mountain", Name: "稳如泰山", Desc: "单场结束时记分为 0 分", Unlocked: steady, Current: boolToInt(steady), Target: 1},
		{Code: "regular", Name: "常客", Desc: "累计参与 ≥ 20 场", Unlocked: gamesCount >= badgeRegularGames, Current: gamesCount, Target: badgeRegularGames},
		{Code: "iron_leg", Name: "铁脚", Desc: "累计参与 ≥ 200 场", Unlocked: gamesCount >= badgeIronLegGames, Current: gamesCount, Target: badgeIronLegGames},
	}
	unlocked := 0
	for _, b := range badges {
		if b.Unlocked {
			unlocked++
		}
	}
	return &UserBadges{Badges: badges, UnlockedCount: unlocked, Total: len(badges)}, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// GetUserStats summarizes the user's ended games (all time) with a trend of
// the last maxTrend games' final scores (chronological).
func (s *Store) GetUserStats(userID int64, maxTrend int) (*UserStats, error) {
	var games []model.Game
	err := s.DB.Where(
		"status = 'ended' AND ended_at IS NOT NULL AND id IN "+
			"(SELECT game_id FROM game_players WHERE user_id = ?) "+
			// 排除用户已删除（软隐藏）的牌局：删了记录就不该再计入战绩/徽章
			"AND id NOT IN (SELECT game_id FROM game_hiddens WHERE user_id = ?)", userID, userID).
		Order("ended_at ASC").Find(&games).Error
	if err != nil {
		return nil, err
	}

	st := &UserStats{Trend: []TrendPoint{}}
	rankSum := 0
	// 本月活跃：以服务器本地时区的自然月为界（与统计页口径一致，均基于 ended_at）
	now := time.Now()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	var recentWinFlags []bool // 滚动窗口：按结束时间正序记录每场是否「胜」，只留最近 7 场
	for _, g := range games {
		totals, _, err := s.AggregateSettlement(g.ID)
		if err != nil {
			continue
		}
		var mine *PlayerTotal
		for i := range totals {
			if totals[i].UserID == userID {
				mine = &totals[i]
			}
		}
		if mine == nil {
			continue
		}
		st.Games++
		// 本月活跃：只数结算成功且本人在场的场次，与 Games 同口径
		if g.EndedAt != nil && !g.EndedAt.Before(monthStart) {
			st.MonthGames++
		}
		st.TotalScore += mine.TotalScore
		rankSum += mine.Rank
		// 与积分榜同口径：胜 = 单场第 1 名且净分 > 0；净分 0 计平场
		win := mine.Rank == 1 && mine.TotalScore > 0
		if win {
			st.Wins++
		}
		recentWinFlags = append(recentWinFlags, win)
		if len(recentWinFlags) > 7 {
			recentWinFlags = recentWinFlags[1:]
		}
		if mine.TotalScore == 0 {
			st.Draws++
		}
		if mine.Rank <= 3 {
			st.Top3++
		}
		if mine.TotalScore > st.BestScore {
			st.BestScore = mine.TotalScore
		}
		st.Trend = append(st.Trend, TrendPoint{
			GameID:  g.ID,
			Name:    g.Name,
			Total:   mine.TotalScore,
			EndedAt: g.EndedAt.Format("01-02"),
		})
	}
	if len(st.Trend) > maxTrend {
		st.Trend = st.Trend[len(st.Trend)-maxTrend:]
	}
	if st.Games > 0 {
		st.WinRate = round2(float64(st.Wins) / float64(st.Games) * 100)
		st.Top3Rate = round2(float64(st.Top3) / float64(st.Games) * 100)
		st.AvgRank = round2(float64(rankSum) / float64(st.Games))
		st.AvgScore = round2(float64(st.TotalScore) / float64(st.Games))
	}
	// 最近 7 场胜场数：与胜率同口径（第 1 名且净分 > 0）。
	// 不能只判净分 > 0——非头名的正分场会被误计成「胜」，和胜率自相矛盾。
	for _, w := range recentWinFlags {
		if w {
			st.RecentWins++
		}
	}
	return st, nil
}

// round2 rounds a float to 2 decimal places.
func round2(f float64) float64 {
	return float64(int(f*100+0.5)) / 100
}

// GetRoundScores returns the scores for each player in a specific round.
func (s *Store) GetRoundScores(roundID int64) ([]RoundScore, error) {
	var subs []model.RoundSubmission
	if err := s.DB.Where("round_id = ?", roundID).Find(&subs).Error; err != nil {
		return nil, err
	}
	result := make([]RoundScore, 0, len(subs))
	for _, sub := range subs {
		round, _ := s.GetRound(roundID)
		result = append(result, RoundScore{
			RoundNumber: round.RoundNumber,
			RoundID:     roundID,
			Score:       sub.Score,
		})
	}
	return result, nil
}

// propTypeValid 席位互动道具类型白名单（与前端道具盒一一对应）。
var propTypeValid = map[string]bool{
	"slipper":  true, // 扔飞拖鞋
	"tea":      true, // 斟杯靓茶
	"kick":     true, // 台下猛踢（仅发送者与目标可见）
	"flower":   true, // 花儿谢了
	"dimsum":   true, // 丢番茄
	"luck":     true, // 吸口欧气
	"firework": true, // 放礼花
	"smoke":    true, // 扔烟雾弹
}

// CreatePropEvent 记录一次道具互动（发送者与目标须为该桌在座玩家）。
func (s *Store) CreatePropEvent(gameID, fromPlayerID, toPlayerID int64, typ string) (*model.PropEvent, error) {
	if !propTypeValid[typ] {
		return nil, errs.ErrInvalidInput
	}
	game, err := s.GetGame(gameID)
	if err != nil {
		return nil, err
	}
	if game.Status != "active" {
		return nil, errs.ErrGameNotActive
	}
	var cnt int64
	if err := s.DB.Model(&model.GamePlayer{}).
		Where("game_id = ? AND id IN ? AND status = 'active'", gameID, []int64{fromPlayerID, toPlayerID}).
		Count(&cnt).Error; err != nil {
		return nil, err
	}
	if cnt != 2 {
		return nil, errs.New("PLAYER_NOT_FOUND", "目标玩家不在本桌", errs.ActionRetry)
	}
	ev := &model.PropEvent{
		GameID:       gameID,
		FromPlayerID: fromPlayerID,
		ToPlayerID:   toPlayerID,
		Type:         typ,
	}
	if err := s.DB.Create(ev).Error; err != nil {
		return nil, err
	}
	return ev, nil
}

// GetPropEventsSince 返回该桌 id > sinceID 的道具事件（时间正序，最多 limit 条）。
func (s *Store) GetPropEventsSince(gameID, sinceID int64, limit int) ([]model.PropEvent, error) {
	var evs []model.PropEvent
	err := s.DB.Where("game_id = ? AND id > ?", gameID, sinceID).
		Order("id ASC").Limit(limit).Find(&evs).Error
	return evs, err
}

// GetPropMaxID 返回该桌道具事件的最大 ID（无事件返回 0）。用于客户端首次进房建立水位，
// 避免 since_id=0 + 分页截断导致历史动画被分批回放。
func (s *Store) GetPropMaxID(gameID int64) (int64, error) {
	var maxID int64
	err := s.DB.Model(&model.PropEvent{}).Where("game_id = ?", gameID).
		Select("COALESCE(MAX(id), 0)").Scan(&maxID).Error
	return maxID, err
}

// ExpireOldFormingGames 组桌超过 24 小时仍未开打（PRD §2.1 rule 6）：
// 没有任何流水 → 直接物理删除，不留「僵尸台」（首页/记录都不该看到它）；
// 万一挂了账（正常路径不可能）则退回原语义，只把状态置为 expired。
// 返回物理删除的房间数。
func (s *Store) ExpireOldFormingGames() (int, error) {
	cutoff := time.Now().Add(-24 * time.Hour)
	var ids []int64
	if err := s.DB.Model(&model.Game{}).
		Where("status = ? AND created_at < ?", "forming", cutoff).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	removed := 0
	for _, id := range ids {
		deleted, err := s.DeleteGameIfNoLedger(id)
		if err != nil {
			return removed, err
		}
		if deleted {
			removed++
			continue
		}
		if err := s.DB.Model(&model.Game{}).Where("id = ? AND status = ?", id, "forming").
			Update("status", "expired").Error; err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// ExpireOldAdjustments marks pending adjustments past their expiry as expired.
func (s *Store) ExpireOldAdjustments() error {
	now := time.Now()
	return s.DB.Model(&model.ScoreAdjustment{}).
		Where("status = ? AND expires_at < ?", "pending", now).
		Update("status", "expired").Error
}

// Transaction wraps fn in a GORM transaction. If fn returns an error, the
// transaction is rolled back. This is used for critical write paths:
// lock round, end game, resolve adjustment (PRD §5.3).
func (s *Store) Transaction(fn func(tx *gorm.DB) error) error {
	return s.DB.Transaction(fn)
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	sqlDB, err := s.DB.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
