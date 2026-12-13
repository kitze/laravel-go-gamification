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

	// Concurrently transfer between users + duplicate retries on shared RequestIDs + concurrent reads.
	const (
		workers      = 8
		uniquePerWkr = 20
	)
	var (
		wg               sync.WaitGroup
		mu               sync.Mutex
		createdTransfers = make(map[string]int)
		replayedCount    int
		errCh            = make(chan error, workers*uniquePerWkr*4)
	)

	// Pairs of goroutines share the exact same sender/recipient and RequestIDs to
	// exercise concurrent duplicate retries deterministically.
	for g := 0; g < workers; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			pairID := id / 2
			sender := users[pairID%len(users)]
			recipient := users[(pairID+1)%len(users)]
			for i := 0; i < uniquePerWkr; i++ {
				res, err := eng.Gift(ctx, gamification.GiftRequest{
					SenderID:    sender,
					RecipientID: recipient,
					Amount:      10,
					RequestID:   fmt.Sprintf("pair-%d-%d", pairID, i),
				})
				if err != nil {
					if !errors.Is(err, gamification.ErrInsufficientBalance) {
						errCh <- fmt.Errorf("unexpected Gift error: %w", err)
					}
				} else {
					mu.Lock()
					if res.Replayed {
						replayedCount++
					} else {
						createdTransfers[res.TransferID]++
					}
					mu.Unlock()
				}
				if _, err := eng.Summary(ctx, sender); err != nil {
					errCh <- fmt.Errorf("Summary(%s): %w", sender, err)
				}
				if _, _, err := eng.Leaderboard(ctx, gamification.PeriodAll, 0, 10); err != nil {
					errCh <- fmt.Errorf("Leaderboard: %w", err)
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatal(err)
	}

	// Verify transfers actually succeeded and duplicate retries were replayed!
	if len(createdTransfers) == 0 {
		t.Fatalf("expected successful transfers, got 0")
	}
	if replayedCount == 0 {
		t.Fatalf("expected concurrent duplicate retries to replay, got 0")
	}
	for tid, count := range createdTransfers {
		if count != 1 {
			t.Fatalf("transfer %s created %d times, want 1", tid, count)
		}
	}

	// Reconcile ledger rows against created transfers: every transfer produces
	// exactly one sent row and one received row.
	totalSentRows := 0
	totalRecvRows := 0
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

		sent, err := eng.Ledger(ctx, u, gamification.FilterSent, 1000, 0)
		if err != nil {
			t.Fatal(err)
		}
		recv, err := eng.Ledger(ctx, u, gamification.FilterReceived, 1000, 0)
		if err != nil {
			t.Fatal(err)
		}
		totalSentRows += len(sent)
		totalRecvRows += len(recv)
	}
	if totalSentRows != len(createdTransfers) || totalRecvRows != len(createdTransfers) {
		t.Fatalf("ledger transfer rows mismatch: sent=%d recv=%d created=%d", totalSentRows, totalRecvRows, len(createdTransfers))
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

func TestAstraRegressionTransferReversalAndBalanceInvariants(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := gamification.New()

	if _, _, err := eng.Award(ctx, gamification.AwardRequest{
		UserID: "alice", Type: gamification.PointArticle, Points: 100, RefID: "art-1", IdempotencyKey: "art-1",
	}); err != nil {
		t.Fatal(err)
	}
	gift, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "alice", RecipientID: "bob", Amount: 40, RequestID: "gift-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Partial transfer reversal (only one leg) must be rejected and leave ledger & indexes intact.
	if n, err := eng.RemoveByRef(ctx, gift.TransferID, gamification.PointTransferSent); !errors.Is(err, gamification.ErrPartialTransferReversal) || n != 0 {
		t.Fatalf("partial transfer reversal (sent) = (%d, %v), want (0, ErrPartialTransferReversal)", n, err)
	}
	if n, err := eng.RemoveByRef(ctx, gift.TransferID, gamification.PointTransferReceived); !errors.Is(err, gamification.ErrPartialTransferReversal) || n != 0 {
		t.Fatalf("partial transfer reversal (received) = (%d, %v), want (0, ErrPartialTransferReversal)", n, err)
	}
	// Gift idempotency index must still replay the original gift.
	replay, err := eng.Gift(ctx, gamification.GiftRequest{
		SenderID: "alice", RecipientID: "bob", Amount: 40, RequestID: "gift-1",
	})
	if err != nil || !replay.Replayed || replay.TransferID != gift.TransferID {
		t.Fatalf("gift replay after rejected partial reversal = (%+v, %v)", replay, err)
	}

	// Reversing alice's initial award after she already gifted 40 must fail (would make balance -40).
	if n, err := eng.RemoveByRef(ctx, "art-1"); !errors.Is(err, gamification.ErrInsufficientBalance) || n != 0 {
		t.Fatalf("reversal creating negative balance = (%d, %v), want (0, ErrInsufficientBalance)", n, err)
	}
	aliceSum, _ := eng.Summary(ctx, "alice")
	bobSum, _ := eng.Summary(ctx, "bob")
	if aliceSum.Balance != 60 || bobSum.Balance != 40 {
		t.Fatalf("failed reversals mutated balances: alice=%d bob=%d", aliceSum.Balance, bobSum.Balance)
	}

	// Bob spends 30 of his 40 received Sparks; reversing the gift now would make Bob's balance -30 -> rejected!
	if _, _, err := eng.Spend(ctx, gamification.SpendRequest{
		UserID: "bob", Amount: 30, RefID: "spend-bob", IdempotencyKey: "spend-bob",
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := eng.RemoveByRef(ctx, gift.TransferID); !errors.Is(err, gamification.ErrInsufficientBalance) || n != 0 {
		t.Fatalf("transfer reversal making recipient negative = (%d, %v), want (0, ErrInsufficientBalance)", n, err)
	}

	// Reverse bob's spend first (restores bob to 40), then full transfer reversal succeeds and conserves 100 Sparks.
	if n, err := eng.RemoveByRef(ctx, "spend-bob"); err != nil || n != 1 {
		t.Fatalf("reverse spend-bob = (%d, %v), want (1, nil)", n, err)
	}
	if n, err := eng.RemoveByRef(ctx, gift.TransferID, gamification.PointTransferSent, gamification.PointTransferReceived); err != nil || n != 2 {
		t.Fatalf("full transfer reversal = (%d, %v), want (2, nil)", n, err)
	}
	aliceSum, _ = eng.Summary(ctx, "alice")
	bobSum, _ = eng.Summary(ctx, "bob")
	if aliceSum.Balance != 100 || bobSum.Balance != 0 {
		t.Fatalf("balances after full reversal: alice=%d bob=%d, want 100 and 0", aliceSum.Balance, bobSum.Balance)
	}
}

func TestAstraRegressionMetadataImmutabilityAndValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := gamification.New()

	tags := []string{"go", "laravel"}
	raw := json.RawMessage(`{"k":1}`)
	blob := []byte("hello")
	labels := map[string]string{"env": "prod"}
	nested := []map[string][]int{{"nums": {1, 2, 3}}}
	numPtr := 7

	entry, created, err := eng.Award(ctx, gamification.AwardRequest{
		UserID:         "alice",
		Type:           gamification.PointArticle,
		Points:         100,
		IdempotencyKey: "meta-1",
		Meta: map[string]any{
			"tags":   tags,
			"raw":    raw,
			"blob":   blob,
			"labels": labels,
			"nested": nested,
			"ptr":    &numPtr,
		},
	})
	if err != nil || !created {
		t.Fatalf("Award with typed metadata failed: (%+v, %v, %v)", entry, created, err)
	}

	// Mutate caller-owned values AND returned entry's metadata.
	tags[0] = "mutated"
	raw[0] = 'X'
	blob[0] = 'Z'
	labels["env"] = "hacked"
	nested[0]["nums"][0] = 999
	numPtr = 42

	entry.Meta["tags"].([]string)[1] = "mutated-ret"
	entry.Meta["labels"].(map[string]string)["env"] = "mutated-ret"
	*entry.Meta["ptr"].(*int) = 99

	// Idempotent replay and Ledger query must still see original values.
	replay, created, err := eng.Award(ctx, gamification.AwardRequest{
		UserID:         "alice",
		Type:           gamification.PointArticle,
		Points:         100,
		IdempotencyKey: "meta-1",
	})
	if err != nil || created {
		t.Fatalf("replay failed: (%+v, %v, %v)", replay, created, err)
	}
	rows, err := eng.Ledger(ctx, "alice", gamification.FilterAll, 10, 0)
	if err != nil || len(rows) != 1 {
		t.Fatalf("Ledger failed: (%+v, %v)", rows, err)
	}

	for _, check := range []*gamification.LedgerEntry{replay, &rows[0]} {
		if got := check.Meta["tags"].([]string); got[0] != "go" || got[1] != "laravel" {
			t.Fatalf("tags mutated: %v", got)
		}
		if got := string(check.Meta["raw"].(json.RawMessage)); got != `{"k":1}` {
			t.Fatalf("raw mutated: %q", got)
		}
		if got := string(check.Meta["blob"].([]byte)); got != "hello" {
			t.Fatalf("blob mutated: %q", got)
		}
		if got := check.Meta["labels"].(map[string]string)["env"]; got != "prod" {
			t.Fatalf("labels mutated: %q", got)
		}
		if got := check.Meta["nested"].([]map[string][]int)[0]["nums"][0]; got != 1 {
			t.Fatalf("nested mutated: %d", got)
		}
		if got := *check.Meta["ptr"].(*int); got != 7 {
			t.Fatalf("ptr mutated: %d", got)
		}
	}

	// Unsupported metadata values must be rejected with ErrInvalidMetadata.
	cyclic := map[string]any{}
	cyclic["self"] = cyclic
	type unexportedStruct struct{ secret int }

	invalidCases := []struct {
		name string
		meta map[string]any
	}{
		{"func", map[string]any{"fn": func() {}}},
		{"chan", map[string]any{"ch": make(chan int)}},
		{"cyclic", cyclic},
		{"unexported struct", map[string]any{"s": unexportedStruct{secret: 1}}},
	}
	for _, tc := range invalidCases {
		if _, _, err := eng.Award(ctx, gamification.AwardRequest{
			UserID: "alice", Type: gamification.PointShortPost, Points: 5, Meta: tc.meta,
		}); !errors.Is(err, gamification.ErrInvalidMetadata) {
			t.Errorf("%s: got err %v, want ErrInvalidMetadata", tc.name, err)
		}
	}
}

func TestAstraRegressionRegistrationPreservesStoreAndNewChecked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Store constructed inside configure callback must not be recreated/replaced by Register.
	initCalls := 0
	eng := gamification.New(func(cfg *gamification.Config) {
		initCalls++
		cfg.Store = gamification.NewMemoryStore()
	})
	storeBefore := eng.Store()
	if _, _, err := eng.AwardAction(ctx, "alice", gamification.PointArticle, "pre-1", "pre-1"); err != nil {
		t.Fatal(err)
	}

	env := newTestEnv(map[string]string{"GAMIFICATION_WINDOW_DAYS": "21"})
	app, err := laravel.New(laravel.Options{
		Config:   config.FromEnv(env),
		Env:      env,
		Packages: []laravel.Package{eng},
	})
	if err != nil {
		t.Fatalf("laravel.New: %v", err)
	}
	defer app.Close()

	if initCalls != 1 {
		t.Fatalf("configure callback ran %d times, want 1", initCalls)
	}
	if eng.Store() != storeBefore {
		t.Fatalf("Register replaced initialized store")
	}
	if eng.Config().WindowDays != 21 {
		t.Fatalf("WindowDays = %d, want 21 from env", eng.Config().WindowDays)
	}
	sum, err := eng.Summary(ctx, "alice")
	if err != nil || sum.Balance != 100 {
		t.Fatalf("pre-registration award lost after Register: (%+v, %v)", sum, err)
	}

	// 2. NewChecked and Register enforce identical validation rules.
	badConfigs := []struct {
		name string
		fn   func(*gamification.Config)
	}{
		{"negative WindowDays", func(c *gamification.Config) { c.WindowDays = -5 }},
		{"negative GiftLimits", func(c *gamification.Config) { c.GiftLimits.MaxPerGift = -1 }},
		{"empty Levels", func(c *gamification.Config) { c.Levels = []gamification.LevelInfo{} }},
		{"unsorted Levels", func(c *gamification.Config) {
			c.Levels = []gamification.LevelInfo{{Level: 1, MinPoints: 100}, {Level: 2, MinPoints: 50}}
		}},
		{"duplicate Level IDs", func(c *gamification.Config) {
			c.Levels = []gamification.LevelInfo{{Level: 1, MinPoints: 0}, {Level: 1, MinPoints: 50}}
		}},
		{"zero badge threshold", func(c *gamification.Config) {
			c.Badges = []gamification.BadgeDefinition{{Key: "bad", Metric: gamification.MetricPosts, Threshold: 0}}
		}},
		{"negative badge threshold", func(c *gamification.Config) {
			c.Badges = []gamification.BadgeDefinition{{Key: "bad", Metric: gamification.MetricPosts, Threshold: -3}}
		}},
		{"empty badge key", func(c *gamification.Config) {
			c.Badges = []gamification.BadgeDefinition{{Key: "", Metric: gamification.MetricPosts, Threshold: 1}}
		}},
		{"duplicate badge key", func(c *gamification.Config) {
			c.Badges = []gamification.BadgeDefinition{
				{Key: "dup", Metric: gamification.MetricPosts, Threshold: 1},
				{Key: "dup", Metric: gamification.MetricPosts, Threshold: 5},
			}
		}},
	}
	for _, tc := range badConfigs {
		if _, err := gamification.NewChecked(tc.fn); err == nil {
			t.Errorf("NewChecked(%s): expected error, got nil", tc.name)
		}
		e := gamification.New(tc.fn)
		badEnv := newTestEnv(nil)
		if _, err := laravel.New(laravel.Options{
			Config:   config.FromEnv(badEnv),
			Env:      badEnv,
			Packages: []laravel.Package{e},
		}); err == nil {
			t.Errorf("Register(%s): expected error, got nil", tc.name)
		}
	}
}

func TestAstraRegressionCustomLevelsAndBadges(t *testing.T) {
	t.Parallel()

	// Nonconsecutive level IDs (1, 3, 5) must advance to next table entry, not report max level.
	table := []gamification.LevelInfo{
		{Level: 1, Name: "Bronze", MinPoints: 0},
		{Level: 3, Name: "Silver", MinPoints: 100},
		{Level: 5, Name: "Gold", MinPoints: 300},
	}
	prog := gamification.ProgressForXPIn(table, 50)
	if prog.Level.Level != 1 || prog.Next == nil || prog.Next.Level != 3 || prog.Remaining != 50 || math.Abs(prog.Ratio-0.5) > 1e-9 {
		t.Fatalf("ProgressForXPIn(nonconsecutive, 50) = %+v", prog)
	}
	finalProg := gamification.ProgressForXPIn(table, 350)
	if finalProg.Level.Level != 5 || finalProg.Next != nil || finalProg.Remaining != 0 || finalProg.Ratio != 1.0 {
		t.Fatalf("ProgressForXPIn(nonconsecutive, 350) = %+v", finalProg)
	}

	// Duplicate thresholds select the highest qualifying rung and point to the following rung.
	dupTable := []gamification.LevelInfo{
		{Level: 1, Name: "A", MinPoints: 0},
		{Level: 2, Name: "B", MinPoints: 0},
		{Level: 3, Name: "C", MinPoints: 100},
	}
	dupProg := gamification.ProgressForXPIn(dupTable, 25)
	if dupProg.Level.Level != 2 || dupProg.Next == nil || dupProg.Next.Level != 3 || dupProg.Remaining != 75 {
		t.Fatalf("ProgressForXPIn(dup thresholds, 25) = %+v", dupProg)
	}

	// Incomplete badge must never round up to 100% (commits-365 at 364/365 = 99.726% -> 99%).
	commits365, ok := gamification.BadgeByKey("commits-365")
	if !ok {
		t.Fatal("commits-365 badge missing")
	}
	if p := gamification.BadgeProgress(commits365, gamification.BadgeStats{gamification.MetricGitHubCommits: 363}); p != 99 {
		t.Fatalf("commits-365 @ 363 progress = %d, want 99", p)
	}
	if p := gamification.BadgeProgress(commits365, gamification.BadgeStats{gamification.MetricGitHubCommits: 364}); p != 99 {
		t.Fatalf("commits-365 @ 364 progress = %d, want 99", p)
	}
	if gamification.Qualifies(commits365, gamification.BadgeStats{gamification.MetricGitHubCommits: 364}) {
		t.Fatal("commits-365 @ 364 should not qualify")
	}
	if p := gamification.BadgeProgress(commits365, gamification.BadgeStats{gamification.MetricGitHubCommits: 365}); p != 100 {
		t.Fatalf("commits-365 @ 365 progress = %d, want 100", p)
	}

	// Standalone Qualifies & BadgeProgress reject nonpositive thresholds consistently.
	for _, th := range []int{0, -5} {
		bad := gamification.BadgeDefinition{Key: "invalid", Metric: gamification.MetricPosts, Threshold: th}
		if gamification.Qualifies(bad, gamification.BadgeStats{}) {
			t.Fatalf("threshold %d qualified on empty stats", th)
		}
		if gamification.Qualifies(bad, gamification.BadgeStats{gamification.MetricPosts: 10}) {
			t.Fatalf("threshold %d qualified on positive stats", th)
		}
		if p := gamification.BadgeProgress(bad, gamification.BadgeStats{gamification.MetricPosts: 10}); p != 0 {
			t.Fatalf("threshold %d progress = %d, want 0", th, p)
		}
	}
}

func TestAstraRegressionShopRedemptionRetryAcrossCatalogUpdates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	store := gamification.NewMemoryStore(gamification.WithStoreClock(func() time.Time { return now }))

	eng1, err := gamification.NewChecked(func(cfg *gamification.Config) {
		cfg.Store = store
		cfg.Now = func() time.Time { return now }
		cfg.ShopCatalog = []gamification.ShopItem{
			{ID: "sticker-pack", Name: "Stickers", Cost: 100, MinLevel: 1, Availability: gamification.ShopAvailable},
			{ID: "other-item", Name: "Other", Cost: 50, MinLevel: 1, Availability: gamification.ShopAvailable},
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng1.Award(ctx, gamification.AwardRequest{
		UserID: "alice", Type: gamification.PointArticle, Points: 500, IdempotencyKey: "seed",
	}); err != nil {
		t.Fatal(err)
	}
	first, created, err := eng1.RedeemShopItem(ctx, "alice", "sticker-pack", "req-42")
	if err != nil || !created || first.Points != -100 {
		t.Fatalf("initial redemption = (%+v, %v, %v)", first, created, err)
	}

	// Engine 2 shares the store, but price increased from 100 -> 250.
	engPriceChanged, _ := gamification.NewChecked(func(cfg *gamification.Config) {
		cfg.Store = store
		cfg.Now = func() time.Time { return now }
		cfg.ShopCatalog = []gamification.ShopItem{
			{ID: "sticker-pack", Name: "Stickers", Cost: 250, MinLevel: 1, Availability: gamification.ShopAvailable},
		}
	})
	// Engine 3 marks item as COMING_SOON.
	engUnavailable, _ := gamification.NewChecked(func(cfg *gamification.Config) {
		cfg.Store = store
		cfg.Now = func() time.Time { return now }
		cfg.ShopCatalog = []gamification.ShopItem{
			{ID: "sticker-pack", Name: "Stickers", Cost: 100, MinLevel: 1, Availability: gamification.ShopComingSoon},
		}
	})
	// Engine 4 removes the item from the catalog entirely.
	engRemoved, _ := gamification.NewChecked(func(cfg *gamification.Config) {
		cfg.Store = store
		cfg.Now = func() time.Time { return now }
		cfg.ShopCatalog = []gamification.ShopItem{
			{ID: "other-item", Name: "Other", Cost: 50, MinLevel: 1, Availability: gamification.ShopAvailable},
		}
	})

	for name, e := range map[string]*gamification.Engine{
		"price changed": engPriceChanged,
		"unavailable":   engUnavailable,
		"removed":       engRemoved,
	} {
		retry, created, err := e.RedeemShopItem(ctx, "alice", "sticker-pack", "req-42")
		if err != nil || created || retry.ID != first.ID || retry.Points != -100 {
			t.Fatalf("%s retry = (%+v, %v, %v), want original entry %s (-100)", name, retry, created, err, first.ID)
		}
	}

	// Reusing the same requestID for a DIFFERENT itemID must still conflict.
	if _, _, err := eng1.RedeemShopItem(ctx, "alice", "other-item", "req-42"); !errors.Is(err, gamification.ErrIdempotencyConflict) {
		t.Fatalf("different itemID with same requestID got %v, want ErrIdempotencyConflict", err)
	}
}

func TestAstraRegressionPeriodWindowJSONRoundTripAndRankForUser(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	rolling := gamification.RollingWindow(30, now)
	rawRolling, err := json.Marshal(rolling)
	if err != nil {
		t.Fatal(err)
	}
	var decodedRolling gamification.PeriodWindow
	if err := json.Unmarshal(rawRolling, &decodedRolling); err != nil {
		t.Fatal(err)
	}
	// Rolling window is (Start, End]: exact Start excluded, interior & exact End included.
	if decodedRolling.Contains(*rolling.Start) {
		t.Fatal("round-tripped rolling window should exclude exact Start")
	}
	if !decodedRolling.Contains(rolling.Start.Add(time.Second)) {
		t.Fatal("round-tripped rolling window should include interior timestamp")
	}
	if !decodedRolling.Contains(*rolling.End) {
		t.Fatal("round-tripped rolling window should include exact End")
	}

	calendar := gamification.LeaderboardWindow(gamification.PeriodToday, 0, now)
	rawCal, err := json.Marshal(calendar)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawCal), "startExclusive") || strings.Contains(string(rawCal), "endInclusive") {
		t.Fatalf("calendar window JSON should omit zero boundary flags: %s", string(rawCal))
	}
	var decodedCal gamification.PeriodWindow
	if err := json.Unmarshal(rawCal, &decodedCal); err != nil {
		t.Fatal(err)
	}
	// Calendar window is [Start, End): exact Start & interior included, exact End excluded.
	if !decodedCal.Contains(*calendar.Start) {
		t.Fatal("round-tripped calendar window should include exact Start")
	}
	if !decodedCal.Contains(calendar.Start.Add(time.Hour)) {
		t.Fatal("round-tripped calendar window should include interior timestamp")
	}
	if decodedCal.Contains(*calendar.End) {
		t.Fatal("round-tripped calendar window should exclude exact End")
	}

	// RankForUser equivalence across ties, absent users, and increased/decreased scores.
	standings := []gamification.Standing{
		{UserID: "charlie", Points: 50},
		{UserID: "bob", Points: 100},
		{UserID: "alice", Points: 100},
		{UserID: "dave", Points: 200},
	}
	rankCases := []struct {
		user string
		pts  int
		want int
	}{
		{"dave", 200, 1},
		{"dave", 250, 1},
		{"dave", 100, 1},
		{"dave", 90, 3},
		{"alice", 100, 2},
		{"alice", 200, 1},
		{"charlie", 50, 4},
		{"charlie", 100, 2},
		{"newcomer", 250, 1},
		{"newcomer", 100, 2},
		{"newcomer", 50, 4},
		{"newcomer", 10, 5},
	}
	for _, tc := range rankCases {
		if got := gamification.RankForUser(standings, tc.user, tc.pts); got != tc.want {
			t.Errorf("RankForUser(%q, %d) = %d, want %d", tc.user, tc.pts, got, tc.want)
		}
	}
}

func TestAstraRegressionLedgerPaginationSliceCapacity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng := gamification.New()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	for i := 0; i < 200; i++ {
		if _, _, err := eng.Award(ctx, gamification.AwardRequest{
			UserID:    "alice",
			Type:      gamification.PointShortPost,
			Points:    5,
			CreatedAt: now.Add(time.Duration(i) * time.Minute),
			Meta:      map[string]any{"idx": i, "tags": []string{"a", "b"}},
		}); err != nil {
			t.Fatal(err)
		}
	}

	page, err := eng.Ledger(ctx, "alice", gamification.FilterAll, 1, 0)
	if err != nil || len(page) != 1 {
		t.Fatalf("Ledger(limit=1) = (%d, %v)", len(page), err)
	}
	if cap(page) != 1 {
		t.Fatalf("cap(page) = %d, want 1 (must not retain full history backing array)", cap(page))
	}
}

func BenchmarkLedgerPaginationSingleEntry(b *testing.B) {
	ctx := context.Background()
	eng := gamification.New()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 2000; i++ {
		_, _, err := eng.Award(ctx, gamification.AwardRequest{
			UserID:    "alice",
			Type:      gamification.PointShortPost,
			Points:    5,
			CreatedAt: now.Add(time.Duration(i) * time.Second),
			Meta: map[string]any{
				"tags":   []string{"go", "sparks", "bench"},
				"nested": map[string]any{"k": "value", "n": i},
			},
		})
		if err != nil {
			b.Fatal(err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		page, err := eng.Ledger(ctx, "alice", gamification.FilterAll, 1, 0)
		if err != nil || len(page) != 1 {
			b.Fatal(err)
		}
	}
}

func BenchmarkRankForUser(b *testing.B) {
	standings := make([]gamification.Standing, 1000)
	for i := range standings {
		standings[i] = gamification.Standing{
			UserID: fmt.Sprintf("user-%d", i),
			Points: i * 10,
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = gamification.RankForUser(standings, "user-500", 5000)
	}
}

func BenchmarkMemoryStoreAwards(b *testing.B) {
	ctx := context.Background()
	store := gamification.NewMemoryStore()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, err := store.Award(ctx, gamification.AwardRequest{
			UserID:    fmt.Sprintf("user-%d", i%50),
			Type:      gamification.PointShortPost,
			Points:    5,
			CreatedAt: now,
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}
