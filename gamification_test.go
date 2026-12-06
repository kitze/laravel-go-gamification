package gamification_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/kitze/laravel-go-gamification"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock {
	return &fakeClock{now: t.UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newTestEnv(extra map[string]string) *config.Env {
	vars := map[string]string{
		"APP_ENV":              string(config.Testing),
		"APP_DEBUG":            "true",
		"APP_KEY":              crypt.GenerateKey(crypt.AES256CBC),
		"BROADCAST_CONNECTION": "discard",
		"CACHE_STORE":          "memory",
		"FEATURE_STORE":        "memory",
		"MAIL_MAILER":          "log",
		"OTEL_SDK_DISABLED":    "true",
		"QUEUE_CONNECTION":     "sync",
		"SESSION_DRIVER":       "memory",
		"SMS_SENDER":           "log",
		"WORKFLOW_STORE":       "memory",
	}
	for k, v := range extra {
		vars[k] = v
	}
	return config.NewEnv(vars)
}

func TestExactTinkererClubLevelCurve(t *testing.T) {
	t.Parallel()

	table := gamification.LevelsTable()
	if len(table) != 10 {
		t.Fatalf("LevelsTable len = %d, want 10", len(table))
	}
	expected := []gamification.LevelInfo{
		{Level: 1, Name: "Curious", MinPoints: 0},
		{Level: 2, Name: "Dabbler", MinPoints: 25},
		{Level: 3, Name: "Tinkerer", MinPoints: 75},
		{Level: 4, Name: "Maker", MinPoints: 150},
		{Level: 5, Name: "Builder", MinPoints: 300},
		{Level: 6, Name: "Hacker", MinPoints: 500},
		{Level: 7, Name: "Engineer", MinPoints: 800},
		{Level: 8, Name: "Architect", MinPoints: 1200},
		{Level: 9, Name: "Wizard", MinPoints: 1800},
		{Level: 10, Name: "Legend", MinPoints: 2500},
	}
	for i, want := range expected {
		if table[i] != want {
			t.Fatalf("level[%d] = %+v, want %+v", i, table[i], want)
		}
		xp, ok := gamification.XPForLevel(want.Level)
		if !ok || xp != want.MinPoints {
			t.Fatalf("XPForLevel(%d) = (%d, %v), want (%d, true)", want.Level, xp, ok, want.MinPoints)
		}
	}
	if _, ok := gamification.XPForLevel(11); ok {
		t.Fatalf("XPForLevel(11) should be false")
	}

	// Boundary checks.
	cases := []struct {
		xp        int
		wantLevel int
		wantName  string
	}{
		{-50, 1, "Curious"},
		{0, 1, "Curious"},
		{24, 1, "Curious"},
		{25, 2, "Dabbler"},
		{74, 2, "Dabbler"},
		{75, 3, "Tinkerer"},
		{150, 4, "Maker"},
		{300, 5, "Builder"},
		{500, 6, "Hacker"},
		{800, 7, "Engineer"},
		{1200, 8, "Architect"},
		{1800, 9, "Wizard"},
		{2499, 9, "Wizard"},
		{2500, 10, "Legend"},
		{99999, 10, "Legend"},
	}
	for _, tc := range cases {
		got := gamification.LevelForXP(tc.xp)
		if got.Level != tc.wantLevel || got.Name != tc.wantName {
			t.Errorf("LevelForXP(%d) = (%d %s), want (%d %s)", tc.xp, got.Level, got.Name, tc.wantLevel, tc.wantName)
		}
	}

	// Progress math at mid-level and max-level.
	prog := gamification.ProgressForXP(50)
	if prog.Level.Level != 2 || prog.Next == nil || prog.Next.Level != 3 {
		t.Fatalf("ProgressForXP(50) unexpected level/next: %+v", prog)
	}
	if prog.EarnedInLevel != 25 || prog.NeededForNext != 50 || prog.Remaining != 25 || math.Abs(prog.Ratio-0.5) > 1e-9 {
		t.Fatalf("ProgressForXP(50) math mismatch: %+v", prog)
	}

	maxProg := gamification.ProgressForXP(3000)
	if maxProg.Level.Level != 10 || maxProg.Next != nil || maxProg.Ratio != 1.0 || maxProg.Remaining != 0 {
		t.Fatalf("ProgressForXP(3000) max mismatch: %+v", maxProg)
	}

	// Privileges check.
	if gamification.HasPrivilege(2, "polls") || !gamification.HasPrivilege(3, "polls") {
		t.Fatalf("polls privilege should unlock at level 3")
	}
	if !gamification.HasPrivilege(7, "giveaway-priority") {
		t.Fatalf("giveaway-priority should unlock at level 7")
	}
}

func TestSparksRulesShopAndGiftPresets(t *testing.T) {
	t.Parallel()

	if gamification.PointValue(gamification.PointArticle) != 100 ||
		gamification.PointValue(gamification.PointShortPost) != 5 ||
		gamification.PointValue(gamification.PointProject) != 20 ||
		gamification.PointValue(gamification.PointComment) != 3 ||
		gamification.PointValue(gamification.PointCommentReceived) != 4 {
		t.Fatalf("unexpected point values")
	}

	if !gamification.IsNonEarningType(gamification.PointTransferReceived) ||
		!gamification.IsNonEarningType(gamification.PointBountyReceived) ||
		gamification.IsNonEarningType(gamification.PointArticle) {
		t.Fatalf("unexpected IsNonEarningType results")
	}

	if gamification.AwardsReactionPoints("u1", "u1") || !gamification.AwardsReactionPoints("u1", "u2") {
		t.Fatalf("AwardsReactionPoints failed self-reaction check")
	}
	if !gamification.AwardsCreatorEngagementPoints("u1", "u2", "ARTICLE") ||
		gamification.AwardsCreatorEngagementPoints("u1", "u2", "UNKNOWN") {
		t.Fatalf("AwardsCreatorEngagementPoints failed")
	}

	// Shop catalog & block reason checks.
	item, ok := gamification.ShopItemByID("merch-discount")
	if !ok || item.Cost != 300 || item.MinLevel != 3 {
		t.Fatalf("unexpected merch-discount item: %+v", item)
	}
	if got := gamification.RedemptionBlockReason(500, 2, item); got != gamification.BlockLevelRequired {
		t.Fatalf("block reason = %q, want LEVEL_REQUIRED", got)
	}
	if got := gamification.RedemptionBlockReason(100, 3, item); got != gamification.BlockInsufficientBalance {
		t.Fatalf("block reason = %q, want INSUFFICIENT_BALANCE", got)
	}
	if got := gamification.RedemptionBlockReason(300, 3, item); got != gamification.BlockNone {
		t.Fatalf("block reason = %q, want none", got)
	}
	comingSoon, _ := gamification.ShopItemByID("pin-post-24h")
	if got := gamification.RedemptionBlockReason(9999, 10, comingSoon); got != gamification.BlockNotAvailable {
		t.Fatalf("block reason = %q, want NOT_AVAILABLE", got)
	}

	// Gift presets & custom greetings.
	if g, ok := gamification.ResolveGiftGreeting("shipped"); !ok || g.Icon != "🚀" {
		t.Fatalf("ResolveGiftGreeting(shipped) failed: %+v %v", g, ok)
	}
	if g, ok := gamification.ResolveGiftGreeting("custom:🔥"); !ok || g.Icon != "🔥" {
		t.Fatalf("ResolveGiftGreeting(custom:🔥) failed: %+v %v", g, ok)
	}
	if _, ok := gamification.ResolveGiftGreeting("custom:  "); ok {
		t.Fatalf("blank custom greeting should fail")
	}
	if r, ok := gamification.PointRewardByID("gold"); !ok || r.Cost != 25 {
		t.Fatalf("PointRewardByID(gold) failed: %+v %v", r, ok)
	}
}

func TestBadgesExact50AndEvaluation(t *testing.T) {
	t.Parallel()

	badges := gamification.DefaultBadges()
	if len(badges) != 50 {
		t.Fatalf("DefaultBadges len = %d, want 50", len(badges))
	}

	// Verify unique keys.
	seen := make(map[string]bool, len(badges))
	for _, b := range badges {
		if seen[b.Key] {
			t.Fatalf("duplicate badge key: %s", b.Key)
		}
		seen[b.Key] = true
	}

	// Empty stats must NOT earn rank or memberNumber badges (zero != rank 1!).
	emptyEval := gamification.EvaluateBadges(badges, gamification.BadgeStats{}, nil)
	if emptyEval.EarnedCount != 0 || len(emptyEval.NewlyEarned) != 0 {
		t.Fatalf("empty stats earned %d badges: %+v", emptyEval.EarnedCount, emptyEval.NewlyEarned)
	}

	stats := gamification.BadgeStats{
		gamification.MetricPosts:        5,
		gamification.MetricArticles:     1,
		gamification.MetricLevel:        5,
		gamification.MetricRank:         3,
		gamification.MetricMemberNumber: 42,
		gamification.MetricIsGamer:      1,
	}
	prevTime := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	eval := gamification.EvaluateBadges(badges, stats, map[string]time.Time{
		"first-post": prevTime,
		// Previously earned badge stays earned even if metric drops.
		"first-comment": prevTime,
	})

	if eval.TotalCount != 50 {
		t.Fatalf("TotalCount = %d, want 50", eval.TotalCount)
	}

	byKey := make(map[string]gamification.EvaluatedBadge, len(eval.Badges))
	for _, b := range eval.Badges {
		byKey[b.Key] = b
	}
	if !byKey["first-post"].Earned || byKey["first-post"].EarnedAt == nil || !byKey["first-post"].EarnedAt.Equal(prevTime) {
		t.Fatalf("first-post should preserve previous earnedAt: %+v", byKey["first-post"])
	}
	if !byKey["first-comment"].Earned || byKey["first-comment"].Progress != 100 {
		t.Fatalf("previously earned first-comment should stay earned")
	}
	if !byKey["posts-5"].Earned || !byKey["first-article"].Earned || !byKey["level-5"].Earned {
		t.Fatalf("expected posts-5, first-article, level-5 to be earned")
	}
	if !byKey["top-3"].Earned || !byKey["top-10"].Earned || byKey["rank-1"].Earned {
		t.Fatalf("rank=3 should earn top-10 and top-3, not rank-1")
	}
	if !byKey["early-100"].Earned || !byKey["gamer"].Earned {
		t.Fatalf("expected early-100 and gamer earned")
	}
	if byKey["posts-10"].Progress != 50 {
		t.Fatalf("posts-10 progress = %d, want 50", byKey["posts-10"].Progress)
	}

	// first-post was already earned so must NOT appear in NewlyEarned.
	for _, nb := range eval.NewlyEarned {
		if nb.Key == "first-post" {
			t.Fatalf("already earned badge first-post should not be in NewlyEarned")
		}
	}
}

func TestLeaderboardWindowsAndCompetitionRanking(t *testing.T) {
	t.Parallel()

	// Wednesday 2026-06-10 15:30 UTC -> Monday of week is 2026-06-08 00:00 UTC.
	now := time.Date(2026, 6, 10, 15, 30, 0, 0, time.UTC)

	dayWin := gamification.LeaderboardWindow(gamification.PeriodToday, 0, now)
	if !dayWin.Start.Equal(time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)) ||
		!dayWin.End.Equal(time.Date(2026, 6, 11, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected today window: %+v", dayWin)
	}

	weekWin := gamification.LeaderboardWindow(gamification.PeriodWeek, 0, now)
	if !weekWin.Start.Equal(time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)) ||
		!weekWin.End.Equal(time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected week window (Monday UTC start): %+v", weekWin)
	}

	prevWeek := gamification.LeaderboardWindow(gamification.PeriodWeek, -1, now)
	if !prevWeek.Start.Equal(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected prevWeek start: %v", prevWeek.Start)
	}
	// Positive offset clamps to 0.
	clamped := gamification.LeaderboardWindow(gamification.PeriodWeek, 5, now)
	if !clamped.Start.Equal(*weekWin.Start) {
		t.Fatalf("positive offset should clamp to current window")
	}

	monthWin := gamification.LeaderboardWindow(gamification.PeriodMonth, 0, now)
	if !monthWin.Start.Equal(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)) ||
		!monthWin.End.Equal(time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected month window: %+v", monthWin)
	}

	allWin := gamification.LeaderboardWindow(gamification.PeriodAll, -3, now)
	if allWin.Start != nil || allWin.End != nil {
		t.Fatalf("all window should be unbounded")
	}

	// Competition ranks (ties 1, 2, 2, 4; ties sorted ascending by userId).
	standings := []gamification.Standing{
		{UserID: "charlie", Points: 50},
		{UserID: "bob", Points: 100},
		{UserID: "alice", Points: 100},
		{UserID: "dave", Points: 200},
	}
	ranked := gamification.RankStandings(standings)
	if len(ranked) != 4 ||
		ranked[0].UserID != "dave" || ranked[0].Rank != 1 ||
		ranked[1].UserID != "alice" || ranked[1].Rank != 2 ||
		ranked[2].UserID != "bob" || ranked[2].Rank != 2 ||
		ranked[3].UserID != "charlie" || ranked[3].Rank != 4 {
		t.Fatalf("unexpected ranked standings: %+v", ranked)
	}

	// RankForUser live adjustment.
	if got := gamification.RankForUser(standings, "charlie", 100); got != 2 {
		t.Fatalf("RankForUser(charlie @ 100) = %d, want 2", got)
	}
	if got := gamification.RankForUser(standings, "dave", 90); got != 3 {
		t.Fatalf("RankForUser(dave dropped to 90) = %d, want 3", got)
	}
}

func TestLedgerAwardsIdempotencyGiftsSpendsAndRollingWindow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	clock := newFakeClock(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	eng := gamification.New(func(cfg *gamification.Config) {
		cfg.Now = clock.Now
		cfg.GiftLimits = gamification.GiftLimits{
			MaxPerGift:          100,
			DailyLimit:          150,
			DailyPerTargetLimit: 120,
			DailyCountLimit:     3,
		}
	})

	// 1. Award with idempotency key prevents double-awarding.
	e1, created, err := eng.AwardAction(ctx, "alice", gamification.PointArticle, "art-1", "article:art-1")
	if err != nil || !created || e1.Points != 100 {
		t.Fatalf("AwardAction #1 = (%+v, %v, %v)", e1, created, err)
	}
	e1Dup, created, err := eng.AwardAction(ctx, "alice", gamification.PointArticle, "art-1", "article:art-1")
	if err != nil || created || e1Dup.ID != e1.ID {
		t.Fatalf("idempotent replay failed: (%+v, %v, %v)", e1Dup, created, err)
	}
	// Reusing same key with different params returns conflict.
	if _, _, err := eng.Award(ctx, gamification.AwardRequest{
		UserID: "bob", Type: gamification.PointArticle, Points: 100, IdempotencyKey: "article:art-1",
	}); !errors.Is(err, gamification.ErrIdempotencyConflict) {
		t.Fatalf("got %v, want ErrIdempotencyConflict", err)
	}

	// 2. Award + RemoveByRef (unlike reversal).
	if _, _, err := eng.AwardAction(ctx, "alice", gamification.PointLikeGiven, "like-9", "like:9:given"); err != nil {
		t.Fatal(err)
	}
	removed, err := eng.RemoveByRef(ctx, "like-9", gamification.PointLikeGiven)
	if err != nil || removed != 1 {
		t.Fatalf("RemoveByRef = (%d, %v), want (1, nil)", removed, err)
	}

	// Give Alice 300 more earned Sparks (total 400 -> Level 5 Builder).
	for i := 0; i < 3; i++ {
		if _, _, err := eng.AwardAction(ctx, "alice", gamification.PointArticle, fmt.Sprintf("art-%d", i+2), fmt.Sprintf("article:%d", i+2)); err != nil {
			t.Fatal(err)
		}
	}

	// 3. Point gifts: validation, limits, idempotency, non-earning rule!
	if _, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "alice", RecipientID: "alice", Amount: 10, RequestID: "self-1",
	}); !errors.Is(err, gamification.ErrSelfTransfer) {
		t.Fatalf("self gift got %v, want ErrSelfTransfer", err)
	}
	if _, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "alice", RecipientID: "bob", Amount: 101, RequestID: "big-1",
	}); !errors.Is(err, gamification.ErrGiftLimitExceeded) {
		t.Fatalf("over MaxPerGift got %v, want ErrGiftLimitExceeded", err)
	}

	gift1, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "alice", RecipientID: "bob", Amount: 80, PresetID: "gold", Message: "Great work!", RequestID: "req-1",
	})
	if err != nil || gift1.Replayed || gift1.SenderBalance != 320 {
		t.Fatalf("gift1 = (%+v, %v)", gift1, err)
	}
	// Replay same RequestID succeeds idempotently without double-debiting!
	gift1Replay, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "alice", RecipientID: "bob", Amount: 80, PresetID: "gold", Message: "Great work!", RequestID: "req-1",
	})
	if err != nil || !gift1Replay.Replayed || gift1Replay.TransferID != gift1.TransferID {
		t.Fatalf("gift1 replay = (%+v, %v)", gift1Replay, err)
	}
	// Replay same RequestID with different amount conflicts.
	if _, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "alice", RecipientID: "bob", Amount: 20, PresetID: "gold", Message: "Great work!", RequestID: "req-1",
	}); !errors.Is(err, gamification.ErrIdempotencyConflict) {
		t.Fatalf("conflicting gift replay got %v, want ErrIdempotencyConflict", err)
	}

	// DailyPerTargetLimit (120): sending 50 more to bob (80+50=130 > 120) must fail.
	if _, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "alice", RecipientID: "bob", Amount: 50, RequestID: "req-2",
	}); !errors.Is(err, gamification.ErrGiftLimitExceeded) {
		t.Fatalf("per-target limit got %v, want ErrGiftLimitExceeded", err)
	}
	// Sending 40 to bob succeeds (80+40=120 <= 120, total today=120 <= 150).
	if _, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "alice", RecipientID: "bob", Amount: 40, RequestID: "req-3",
	}); err != nil {
		t.Fatalf("gift req-3 failed: %v", err)
	}
	// DailyLimit (150): sending 40 to charlie (120+40=160 > 150) must fail.
	if _, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "alice", RecipientID: "charlie", Amount: 40, RequestID: "req-4",
	}); !errors.Is(err, gamification.ErrGiftLimitExceeded) {
		t.Fatalf("daily limit got %v, want ErrGiftLimitExceeded", err)
	}

	// Bob received 120 Sparks via gifts -> spendable balance = 120, but EarnedTotal & Earned30d MUST be 0!
	bobSum, err := eng.Summary(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if bobSum.Balance != 120 || bobSum.EarnedTotal != 0 || bobSum.Earned30d != 0 || bobSum.Level.Level != 1 {
		t.Fatalf("bob gift summary must not inflate earned/level: %+v", bobSum)
	}

	// 4. Shop redemption: Alice has balance=280, earned30d=400 (Level 5).
	// merch-discount costs 300 (minLevel 3) -> insufficient balance!
	if _, _, err := eng.RedeemShopItem(ctx, "alice", "merch-discount", "shop-1"); !errors.Is(err, gamification.ErrInsufficientBalance) {
		t.Fatalf("merch-discount with 280 balance got %v, want ErrInsufficientBalance", err)
	}
	// Top up Alice +50 earned -> balance 330, earned30d 450.
	if _, _, err := eng.Award(ctx, gamification.AwardRequest{
		UserID: "alice", Type: gamification.PointProject, Points: 50, IdempotencyKey: "proj-topup",
	}); err != nil {
		t.Fatal(err)
	}
	// Now merch-discount succeeds and is idempotent!
	red, created, err := eng.RedeemShopItem(ctx, "alice", "merch-discount", "shop-1")
	if err != nil || !created || red.Points != -300 {
		t.Fatalf("RedeemShopItem = (%+v, %v, %v)", red, created, err)
	}
	redDup, created, err := eng.RedeemShopItem(ctx, "alice", "merch-discount", "shop-1")
	if err != nil || created || redDup.ID != red.ID {
		t.Fatalf("RedeemShopItem replay = (%+v, %v, %v)", redDup, created, err)
	}
	// Coming soon item is blocked.
	if _, _, err := eng.RedeemShopItem(ctx, "alice", "pin-post-24h", "shop-2"); !errors.Is(err, gamification.ErrItemUnavailable) {
		t.Fatalf("coming soon got %v, want ErrItemUnavailable", err)
	}
	// Bob has balance 120 but level 1 -> custom Spend with MinLevel 2 fails with ErrLevelRequired.
	if _, _, err := eng.Spend(ctx, gamification.SpendRequest{
		UserID: "bob", Amount: 50, MinLevel: 2, IdempotencyKey: "bob-spend-1",
	}); !errors.Is(err, gamification.ErrLevelRequired) {
		t.Fatalf("bob low level spend got %v, want ErrLevelRequired", err)
	}

	// Spending reduced Alice's balance to 30, while Earned30d stays 450 (Level 5 Builder)!
	aliceSum, err := eng.Summary(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if aliceSum.Balance != 30 || aliceSum.Earned30d != 450 || aliceSum.Level.Level != 5 {
		t.Fatalf("unexpected alice summary after spend: %+v", aliceSum)
	}

	// 5. Ledger filters.
	spentRows, _ := eng.Ledger(ctx, "alice", gamification.FilterSpent, 10, 0)
	sentRows, _ := eng.Ledger(ctx, "alice", gamification.FilterSent, 10, 0)
	recvRows, _ := eng.Ledger(ctx, "bob", gamification.FilterReceived, 10, 0)
	if len(spentRows) != 1 || len(sentRows) != 2 || len(recvRows) != 2 {
		t.Fatalf("unexpected ledger filter counts: spent=%d sent=%d recv=%d", len(spentRows), len(sentRows), len(recvRows))
	}

	// 6. Leaderboard excludes Bob's gift-only inflows!
	leaders, _, err := eng.Leaderboard(ctx, gamification.PeriodAll, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(leaders) != 1 || leaders[0].UserID != "alice" || leaders[0].Points != 450 {
		t.Fatalf("unexpected leaderboard: %+v", leaders)
	}

	// 7. Advance 31 days: Alice's 30d rolling XP decays to 0 (Level 1), while lifetime EarnedTotal & Balance remain intact!
	clock.Advance(31 * 24 * time.Hour)
	aliceLater, err := eng.Summary(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if aliceLater.Balance != 30 || aliceLater.EarnedTotal != 450 || aliceLater.Earned30d != 0 || aliceLater.Level.Level != 1 {
		t.Fatalf("unexpected rolling window decay summary: %+v", aliceLater)
	}
}

func TestConcurrentLedgerConservationAndRace(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	eng := gamification.New()

	// Seed 4 users with 500 Sparks each (total = 2000).
	users := []string{"u0", "u1", "u2", "u3"}
	for _, u := range users {
		if _, _, err := eng.Award(ctx, gamification.AwardRequest{
			UserID: u, Type: gamification.PointArticle, Points: 500, IdempotencyKey: "seed:" + u,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Concurrently transfer between users + duplicate retries + concurrent reads.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sender := users[id%len(users)]
			recipient := users[(id+1)%len(users)]
			for i := 0; i < 30; i++ {
				_, _ = eng.Gift(ctx, gamification.GiftRequest{
					SenderID:    sender,
					RecipientID: recipient,
					Amount:      10,
					RequestID:   fmt.Sprintf("g-%d-%d", id, i),
				})
				// Concurrent read operations.
				_, _ = eng.Summary(ctx, sender)
				_, _, _ = eng.Leaderboard(ctx, gamification.PeriodAll, 0, 10)
			}
		}(g)
	}
	wg.Wait()

	// Conservation check: total balance across all 4 users must remain exactly 2000,
	// and no user can ever go negative!
	totalBalance := 0
	for _, u := range users {
		sum, err := eng.Summary(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		if sum.Balance < 0 {
			t.Fatalf("user %s went negative: %d", u, sum.Balance)
		}
		totalBalance += sum.Balance
	}
	if totalBalance != 2000 {
		t.Fatalf("total balance = %d, want 2000 (Sparks conservation violated)", totalBalance)
	}
}

func TestLaravelPackageIntegration(t *testing.T) {
	t.Parallel()

	eng := gamification.New()
	env := newTestEnv(map[string]string{
		"GAMIFICATION_WINDOW_DAYS":           "14",
		"GAMIFICATION_GIFT_DAILY_LIMIT":      "250",
		"GAMIFICATION_GIFT_PER_TARGET_LIMIT": "100",
		"GAMIFICATION_GIFT_MAX_AMOUNT":       "50",
	})
	app, err := laravel.New(laravel.Options{
		Config:   config.FromEnv(env),
		Env:      env,
		Packages: []laravel.Package{eng},
		Routes: laravel.Routes{
			API: func(route *routing.Router, _ *config.Config) {
				route.Post("/award", func(r *web.Request) *web.Response {
					g := gamification.From(r)
					_, _, err := g.AwardAction(r, "u1", gamification.PointArticle, "a1", "a1")
					if err != nil {
						return web.Fail(err)
					}
					sum, err := g.Summary(r, "u1")
					if err != nil {
						return web.Fail(err)
					}
					return web.JSON(sum)
				})
			},
		},
	})
	if err != nil {
		t.Fatalf("laravel.New: %v", err)
	}
	defer app.Close()

	cfg := eng.Config()
	if cfg.WindowDays != 14 || cfg.GiftLimits.DailyLimit != 250 || cfg.GiftLimits.DailyPerTargetLimit != 100 || cfg.GiftLimits.MaxPerGift != 50 {
		t.Fatalf("unexpected env config: %+v", cfg)
	}
	if gamification.From(app.Context(context.Background())) != eng {
		t.Fatalf("gamification.From did not return registered engine")
	}

	srv := httptest.NewServer(app)
	defer srv.Close()

	resp, err := srv.Client().Post(srv.URL+"/api/award", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var sum gamification.WalletSummary
	if err := json.NewDecoder(resp.Body).Decode(&sum); err != nil {
		t.Fatal(err)
	}
	if sum.Balance != 100 || sum.Level.Level != 3 || sum.Level.Name != "Tinkerer" {
		t.Fatalf("unexpected wallet summary: %+v", sum)
	}

	// Startup validation error on negative gift limit.
	badEng := gamification.New(func(cfg *gamification.Config) {
		cfg.GiftLimits.DailyLimit = -10
	})
	badEnv := newTestEnv(nil)
	if _, err := laravel.New(laravel.Options{
		Config:   config.FromEnv(badEnv),
		Env:      badEnv,
		Packages: []laravel.Package{badEng},
	}); err == nil || !strings.Contains(err.Error(), "GiftLimits") {
		t.Fatalf("got %v, want GiftLimits validation error", err)
	}
}

func TestSecurityAuditRegressions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	// 1. Ledger overflow rejected rather than wrapping balance/earned negative.
	eng := gamification.New(func(cfg *gamification.Config) {
		cfg.Now = func() time.Time { return now }
		cfg.GiftLimits = gamification.GiftLimits{DailyLimit: math.MaxInt}
	})
	if _, _, err := eng.Award(ctx, gamification.AwardRequest{
		UserID: "rich", Type: gamification.PointArticle, Points: math.MaxInt, IdempotencyKey: "k-max",
	}); err != nil {
		t.Fatalf("Award MaxInt: %v", err)
	}
	if _, _, err := eng.Award(ctx, gamification.AwardRequest{
		UserID: "rich", Type: gamification.PointArticle, Points: 1, IdempotencyKey: "k-overflow",
	}); !errors.Is(err, gamification.ErrInvalidAmount) {
		t.Fatalf("overflow Award err = %v, want ErrInvalidAmount", err)
	}

	// 2. Daily gift limit overflow check: send MaxInt-1, top-up 10 (wait: spendable balance=1, earned=MaxInt -> use TransferReceived!),
	// then sending 2 exceeds DailyLimit=MaxInt without wrapping negative.
	if _, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "rich", RecipientID: "peer", Amount: math.MaxInt - 1, RequestID: "huge-1",
	}); err != nil {
		t.Fatalf("huge gift 1: %v", err)
	}
	// Transfer 5 back from peer to rich so rich has balance=6 without changing earnedTotal.
	if _, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "peer", RecipientID: "rich", Amount: 5, RequestID: "back-1",
	}); err != nil {
		t.Fatalf("transfer back: %v", err)
	}
	if _, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "rich", RecipientID: "peer", Amount: 2, RequestID: "huge-2",
	}); !errors.Is(err, gamification.ErrGiftLimitExceeded) {
		t.Fatalf("overflowing daily limit err = %v, want ErrGiftLimitExceeded", err)
	}

	// 3. Cross-sender delimiter collision prevented ("a:b"+"c" vs "a"+"b:c").
	eng2 := gamification.New(func(cfg *gamification.Config) {
		cfg.Now = func() time.Time { return now }
		cfg.GiftLimits = gamification.GiftLimits{DailyCountLimit: 1}
	})
	_, _, _ = eng2.Award(ctx, gamification.AwardRequest{UserID: "a:b", Type: gamification.PointArticle, Points: 50, RefID: "r1", IdempotencyKey: "seed-ab"})
	gAB, err := eng2.Gift(ctx, gamification.GiftRequest{
		SenderID: "a:b", RecipientID: "dest", Amount: 10, RequestID: "c",
		Meta: map[string]any{"nested": map[string]any{"v": "orig"}},
	})
	if err != nil || gAB.Replayed {
		t.Fatalf("gift from a:b failed: (%+v, %v)", gAB, err)
	}
	// User "a" has 0 balance; must NOT replay "a:b"'s gift!
	if _, err := eng2.Gift(ctx, gamification.GiftRequest{
		SenderID: "a", RecipientID: "dest", Amount: 10, RequestID: "b:c",
	}); !errors.Is(err, gamification.ErrInsufficientBalance) {
		t.Fatalf("cross-sender collision err = %v, want ErrInsufficientBalance", err)
	}

	// 4. Deep-cloned Meta prevents mutation aliasing across GiftResult replays.
	gAB.SenderEntry.Meta["nested"].(map[string]any)["v"] = "hacked"
	gABReplay, err := eng2.Gift(ctx, gamification.GiftRequest{
		SenderID: "a:b", RecipientID: "dest", Amount: 10, RequestID: "c",
	})
	if err != nil || !gABReplay.Replayed {
		t.Fatalf("replay failed: (%+v, %v)", gABReplay, err)
	}
	if got := gABReplay.SenderEntry.Meta["nested"].(map[string]any)["v"]; got != "orig" {
		t.Fatalf("GiftResult replay leaked mutated Meta: got %v", got)
	}

	// 5. RemoveByRef on transfer clears gift idempotency cache and daily gift count limit.
	if removed, err := eng2.RemoveByRef(ctx, gAB.TransferID); err != nil || removed != 2 {
		t.Fatalf("RemoveByRef(transfer) = (%d, %v), want (2, nil)", removed, err)
	}
	// DailyCountLimit is 1; after reversing the gift, a:b can send a new gift today (and reusing req "c" creates fresh, not stale replay).
	gFresh, err := eng2.Gift(ctx, gamification.GiftRequest{
		SenderID: "a:b", RecipientID: "dest", Amount: 10, RequestID: "c",
	})
	if err != nil || gFresh.Replayed {
		t.Fatalf("gift after RemoveByRef = (%+v, %v), want fresh non-replayed transfer", gFresh, err)
	}

	// 6. Award idempotency replay rejects changed RefID.
	if _, _, err := eng2.Award(ctx, gamification.AwardRequest{
		UserID: "a:b", Type: gamification.PointArticle, Points: 50, RefID: "different-ref", IdempotencyKey: "seed-ab",
	}); !errors.Is(err, gamification.ErrIdempotencyConflict) {
		t.Fatalf("Award replay with changed RefID err = %v, want ErrIdempotencyConflict", err)
	}

	// 7. Engine.Leaderboard(PeriodRolling30d) honors custom Config.WindowDays.
	eng7 := gamification.New(func(cfg *gamification.Config) {
		cfg.WindowDays = 7
		cfg.Now = func() time.Time { return now }
	})
	_, _, _ = eng7.Award(ctx, gamification.AwardRequest{
		UserID: "old_user", Type: gamification.PointArticle, Points: 100, CreatedAt: now.AddDate(0, 0, -10),
	})
	_, _, _ = eng7.Award(ctx, gamification.AwardRequest{
		UserID: "recent_user", Type: gamification.PointArticle, Points: 50, CreatedAt: now.AddDate(0, 0, -3),
	})
	lb, _, err := eng7.Leaderboard(ctx, gamification.PeriodRolling30d, 0, 10)
	if err != nil || len(lb) != 1 || lb[0].UserID != "recent_user" {
		t.Fatalf("Leaderboard(30d) ignored WindowDays=7: got %+v, err=%v", lb, err)
	}

	// 8. Large RollingWindow / negative LeaderboardWindow offset do not overflow duration.
	bigWin := gamification.RollingWindow(106752, now)
	if bigWin.Start == nil || bigWin.End == nil || !bigWin.Start.Before(*bigWin.End) {
		t.Fatalf("RollingWindow(106752) overflowed: %+v", bigWin)
	}
	farPast := gamification.LeaderboardWindow(gamification.PeriodRolling30d, -4000, now)
	if farPast.Start == nil || farPast.End == nil || !farPast.Start.Before(*farPast.End) || !farPast.End.Before(now) {
		t.Fatalf("LeaderboardWindow(-4000) overflowed: %+v", farPast)
	}

	// 9. BadgeProgress returns 100 for MaxInt instead of float-to-int overflow to 0.
	b := gamification.BadgeDefinition{Key: "first-post", Metric: gamification.MetricPosts, Threshold: 1}
	if pct := gamification.BadgeProgress(b, gamification.BadgeStats{gamification.MetricPosts: math.MaxInt}); pct != 100 {
		t.Fatalf("BadgeProgress(MaxInt) = %d, want 100", pct)
	}

	// 10. ProgressForXP(MinInt) saturates Remaining instead of wrapping negative -> 0.
	progMin := gamification.ProgressForXP(math.MinInt)
	if progMin.Remaining <= 0 {
		t.Fatalf("ProgressForXP(MinInt).Remaining = %d, want > 0", progMin.Remaining)
	}
}
