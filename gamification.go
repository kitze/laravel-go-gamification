// Package gamification implements the Tinkerer Club Sparks, XP, levels,
// achievements/badges, leaderboards, point gifts, and shop redemption ledger.
//
// It works both as a standalone Go library (via [New] or package-level pure
// functions) and as an idiomatic [laravel.Package] installed in
// laravel.Options.Packages (accessed via [From]).
package gamification

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	laravel "go.laravel.com"
)

// Config configures a gamification [Engine].
type Config struct {
	// WindowDays is the rolling window in days used for member levels and 30d
	// leaderboards. GAMIFICATION_WINDOW_DAYS sets it (default 30).
	WindowDays int

	// Levels overrides the level curve. Defaults to the canonical 10-level
	// Tinkerer Club curve ([LevelsTable]).
	Levels []LevelInfo

	// PointValues overrides the Sparks awarded per [PointType]. Defaults to
	// [DefaultPointValues].
	PointValues map[PointType]int

	// Badges overrides the badge catalog. Defaults to [DefaultBadges].
	Badges []BadgeDefinition

	// ShopCatalog overrides the shop items catalog. Defaults to [ShopCatalog].
	ShopCatalog []ShopItem

	// GiftLimits configures optional transfer safety caps (MaxPerGift,
	// DailyLimit, DailyPerTargetLimit, DailyCountLimit).
	// GAMIFICATION_GIFT_MAX_AMOUNT, GAMIFICATION_GIFT_DAILY_LIMIT,
	// GAMIFICATION_GIFT_PER_TARGET_LIMIT, GAMIFICATION_GIFT_DAILY_COUNT set them.
	GiftLimits GiftLimits

	// Store overrides the persistence backend. Defaults to an in-memory
	// [MemoryStore].
	Store LedgerStore

	// Now overrides the clock (defaults to time.Now), useful for deterministic tests.
	Now func() time.Time
}

// DefaultConfig returns a [Config] with Tinkerer Club defaults.
func DefaultConfig() Config {
	return Config{
		WindowDays:  DefaultWindowDays,
		Levels:      LevelsTable(),
		PointValues: DefaultPointValues(),
		Badges:      DefaultBadges(),
		ShopCatalog: ShopCatalog(),
	}
}

// Validate checks that the configuration is internally consistent.
func (c Config) Validate() error {
	return c.validate()
}

func (c Config) validate() error {
	if c.WindowDays <= 0 {
		return errors.New("gamification: WindowDays must be positive")
	}
	if len(c.Levels) == 0 {
		return errors.New("gamification: Levels must contain at least one level")
	}
	seenLevels := make(map[int]struct{}, len(c.Levels))
	for i, lvl := range c.Levels {
		if i > 0 && lvl.MinPoints < c.Levels[i-1].MinPoints {
			return fmt.Errorf("gamification: Levels must be sorted by ascending MinPoints (index %d)", i)
		}
		if _, dup := seenLevels[lvl.Level]; dup {
			return fmt.Errorf("gamification: duplicate Level %d (index %d)", lvl.Level, i)
		}
		seenLevels[lvl.Level] = struct{}{}
	}
	if c.GiftLimits.MaxPerGift < 0 ||
		c.GiftLimits.DailyLimit < 0 ||
		c.GiftLimits.DailyPerTargetLimit < 0 ||
		c.GiftLimits.DailyCountLimit < 0 {
		return errors.New("gamification: GiftLimits values cannot be negative")
	}
	seenBadges := make(map[string]struct{}, len(c.Badges))
	for i, b := range c.Badges {
		if b.Key == "" {
			return fmt.Errorf("gamification: badge at index %d must have a non-empty Key", i)
		}
		if _, dup := seenBadges[b.Key]; dup {
			return fmt.Errorf("gamification: duplicate badge Key %q (index %d)", b.Key, i)
		}
		if b.Threshold <= 0 {
			return fmt.Errorf("gamification: badge %q Threshold must be positive (got %d)", b.Key, b.Threshold)
		}
		seenBadges[b.Key] = struct{}{}
	}
	return nil
}

type configOverrides struct {
	windowDays          bool
	maxPerGift          bool
	dailyLimit          bool
	dailyPerTargetLimit bool
	dailyCountLimit     bool
}

// Engine coordinates levels, Sparks rules, badges, leaderboards, point gifts,
// and shop redemptions backed by a [LedgerStore]. Engine implements
// [laravel.Package].
type Engine struct {
	mu          sync.RWMutex
	initialized bool
	overrides   configOverrides
	cfg         Config
	store       LedgerStore
}

// New creates a gamification [Engine] with [DefaultConfig] modified by
// configure functions. It is ready for standalone use immediately and may also
// be installed into Laravel via laravel.Options.Packages.
//
// For standalone engines where configuration errors should be checked eagerly
// (without Laravel [Engine.Register]), use [NewChecked].
func New(configure ...func(*Config)) *Engine {
	cfg, overrides := buildConfigWithOverrides(DefaultConfig(), configure)
	return &Engine{
		initialized: true,
		overrides:   overrides,
		cfg:         cfg,
		store:       resolveStore(cfg),
	}
}

// NewChecked creates a gamification [Engine] and validates the resulting
// [Config] using the same rules enforced by [Engine.Register].
func NewChecked(configure ...func(*Config)) (*Engine, error) {
	cfg, overrides := buildConfigWithOverrides(DefaultConfig(), configure)
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &Engine{
		initialized: true,
		overrides:   overrides,
		cfg:         cfg,
		store:       resolveStore(cfg),
	}, nil
}

func buildConfigWithOverrides(base Config, configure []func(*Config)) (Config, configOverrides) {
	cfg := base
	for _, fn := range configure {
		if fn != nil {
			fn(&cfg)
		}
	}
	overrides := configOverrides{
		windowDays:          cfg.WindowDays != base.WindowDays,
		maxPerGift:          cfg.GiftLimits.MaxPerGift != base.GiftLimits.MaxPerGift,
		dailyLimit:          cfg.GiftLimits.DailyLimit != base.GiftLimits.DailyLimit,
		dailyPerTargetLimit: cfg.GiftLimits.DailyPerTargetLimit != base.GiftLimits.DailyPerTargetLimit,
		dailyCountLimit:     cfg.GiftLimits.DailyCountLimit != base.GiftLimits.DailyCountLimit,
	}
	return finalizeConfig(cfg), overrides
}

func finalizeConfig(cfg Config) Config {
	if cfg.WindowDays == 0 {
		cfg.WindowDays = DefaultWindowDays
	}
	if cfg.Levels == nil {
		cfg.Levels = LevelsTable()
	} else {
		cfg.Levels = slices.Clone(cfg.Levels)
	}
	if cfg.PointValues == nil {
		cfg.PointValues = DefaultPointValues()
	} else {
		cfg.PointValues = maps.Clone(cfg.PointValues)
	}
	if cfg.Badges == nil {
		cfg.Badges = DefaultBadges()
	} else {
		cfg.Badges = slices.Clone(cfg.Badges)
	}
	if cfg.ShopCatalog == nil {
		cfg.ShopCatalog = ShopCatalog()
	} else {
		cfg.ShopCatalog = slices.Clone(cfg.ShopCatalog)
	}
	return cfg
}

func resolveStore(cfg Config) LedgerStore {
	if cfg.Store != nil {
		return cfg.Store
	}
	if cfg.Now != nil {
		return NewMemoryStore(WithStoreClock(cfg.Now))
	}
	return NewMemoryStore()
}

// Register installs the gamification [Engine] into a Laravel application as a
// service accessible via [From]. It reads GAMIFICATION_* environment variables
// for settings not explicitly overridden in [New], preserves any already
// initialized store, and validates settings.
func (e *Engine) Register(app *laravel.Registrar) error {
	env := app.Env()

	e.mu.Lock()
	cfg := e.cfg
	if !e.initialized {
		cfg = DefaultConfig()
	}
	if !e.overrides.windowDays {
		cfg.WindowDays = env.Int("GAMIFICATION_WINDOW_DAYS", cfg.WindowDays)
	}
	if !e.overrides.maxPerGift {
		cfg.GiftLimits.MaxPerGift = env.Int("GAMIFICATION_GIFT_MAX_AMOUNT", cfg.GiftLimits.MaxPerGift)
	}
	if !e.overrides.dailyLimit {
		cfg.GiftLimits.DailyLimit = env.Int("GAMIFICATION_GIFT_DAILY_LIMIT", cfg.GiftLimits.DailyLimit)
	}
	if !e.overrides.dailyPerTargetLimit {
		cfg.GiftLimits.DailyPerTargetLimit = env.Int("GAMIFICATION_GIFT_PER_TARGET_LIMIT", cfg.GiftLimits.DailyPerTargetLimit)
	}
	if !e.overrides.dailyCountLimit {
		cfg.GiftLimits.DailyCountLimit = env.Int("GAMIFICATION_GIFT_DAILY_COUNT", cfg.GiftLimits.DailyCountLimit)
	}

	cfg = finalizeConfig(cfg)
	if err := cfg.validate(); err != nil {
		e.mu.Unlock()
		return err
	}

	e.cfg = cfg
	if e.store == nil {
		e.store = resolveStore(cfg)
	}
	e.initialized = true
	e.mu.Unlock()

	app.Services(e)
	return nil
}

// From returns the [Engine] registered in ctx's Laravel application.
func From(ctx context.Context) *Engine {
	return laravel.ServicesOf[*Engine](ctx)
}

// Config returns a snapshot of the engine's active configuration.
func (e *Engine) Config() Config {
	e.mu.RLock()
	defer e.mu.RUnlock()
	cp := e.cfg
	cp.Levels = slices.Clone(e.cfg.Levels)
	cp.PointValues = maps.Clone(e.cfg.PointValues)
	cp.Badges = slices.Clone(e.cfg.Badges)
	cp.ShopCatalog = slices.Clone(e.cfg.ShopCatalog)
	return cp
}

// Store returns the engine's underlying [LedgerStore].
func (e *Engine) Store() LedgerStore {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.store
}

func (e *Engine) now() time.Time {
	e.mu.RLock()
	fn := e.cfg.Now
	e.mu.RUnlock()
	if fn != nil {
		return fn().UTC()
	}
	return time.Now().UTC()
}

// LevelsTable returns a copy of the engine's configured level curve.
func (e *Engine) LevelsTable() []LevelInfo {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return slices.Clone(e.cfg.Levels)
}

// LevelForXP evaluates xp against the engine's configured level curve.
func (e *Engine) LevelForXP(xp int) LevelInfo {
	e.mu.RLock()
	levels := e.cfg.Levels
	e.mu.RUnlock()
	return LevelForXPIn(levels, xp)
}

// XPForLevel looks up the threshold for level in the engine's level curve.
func (e *Engine) XPForLevel(level int) (int, bool) {
	e.mu.RLock()
	levels := e.cfg.Levels
	e.mu.RUnlock()
	return XPForLevelIn(levels, level)
}

// ProgressForXP computes progress against the engine's level curve.
func (e *Engine) ProgressForXP(xp int) LevelProgress {
	e.mu.RLock()
	levels := e.cfg.Levels
	e.mu.RUnlock()
	return ProgressForXPIn(levels, xp)
}

// Badges returns a copy of the engine's configured badge definitions.
func (e *Engine) Badges() []BadgeDefinition {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return slices.Clone(e.cfg.Badges)
}

// ShopCatalog returns a copy of the engine's configured shop items.
func (e *Engine) ShopCatalog() []ShopItem {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return slices.Clone(e.cfg.ShopCatalog)
}

// EvaluateBadges evaluates the engine's configured badges against stats.
func (e *Engine) EvaluateBadges(stats BadgeStats, alreadyEarned map[string]time.Time) BadgeEvaluation {
	e.mu.RLock()
	defs := slices.Clone(e.cfg.Badges)
	e.mu.RUnlock()
	return EvaluateBadges(defs, stats, alreadyEarned)
}

// Award atomically credits points using the configured [LedgerStore].
func (e *Engine) Award(ctx context.Context, req AwardRequest) (*LedgerEntry, bool, error) {
	if req.CreatedAt.IsZero() {
		req.CreatedAt = e.now()
	}
	return e.Store().Award(ctx, req)
}

// AwardAction credits the configured default Sparks value for pointType
// (e.g. [PointArticle] -> 100 Sparks), deduplicating on idempotencyKey.
func (e *Engine) AwardAction(ctx context.Context, userID string, pointType PointType, refID, idempotencyKey string) (*LedgerEntry, bool, error) {
	e.mu.RLock()
	pts := e.cfg.PointValues[pointType]
	e.mu.RUnlock()
	return e.Award(ctx, AwardRequest{
		UserID:         userID,
		Type:           pointType,
		Points:         pts,
		RefID:          refID,
		IdempotencyKey: idempotencyKey,
	})
}

// RemoveByRef reverses point events associated with refID (optionally limited
// to types).
func (e *Engine) RemoveByRef(ctx context.Context, refID string, types ...PointType) (int, error) {
	return e.Store().RemoveByRef(ctx, refID, types)
}

// Gift atomically transfers Sparks from sender to recipient subject to the
// engine's configured [GiftLimits] and RequestID idempotency.
func (e *Engine) Gift(ctx context.Context, req GiftRequest) (*GiftResult, error) {
	e.mu.RLock()
	limits := e.cfg.GiftLimits
	store := e.store
	e.mu.RUnlock()
	if req.CreatedAt.IsZero() {
		req.CreatedAt = e.now()
	}
	return store.Transfer(ctx, req, limits)
}

// Spend atomically debits Sparks from a member's wallet.
func (e *Engine) Spend(ctx context.Context, req SpendRequest) (*LedgerEntry, bool, error) {
	e.mu.RLock()
	levels := slices.Clone(e.cfg.Levels)
	windowDays := e.cfg.WindowDays
	store := e.store
	e.mu.RUnlock()
	if req.CreatedAt.IsZero() {
		req.CreatedAt = e.now()
	}
	if len(req.Levels) == 0 {
		req.Levels = levels
	}
	if req.WindowDays <= 0 {
		req.WindowDays = windowDays
	}
	return store.Spend(ctx, req)
}

// RedeemShopItem validates item availability, member rolling-window level,
// spendable balance, and requestID idempotency, then atomically debits the
// item's cost from the member's wallet.
//
// If requestID was already committed for (userID, itemID), the original
// committed entry is replayed regardless of subsequent catalog price,
// availability, or membership changes.
func (e *Engine) RedeemShopItem(ctx context.Context, userID, itemID, requestID string) (*LedgerEntry, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	e.mu.RLock()
	catalog := e.cfg.ShopCatalog
	store := e.store
	e.mu.RUnlock()

	idemKey := ""
	if requestID != "" {
		idemKey = fmt.Sprintf("shop:%s:%s", escapeKeyPart(userID), escapeKeyPart(requestID))
	}

	lookupStore, hasLookup := store.(idempotencyLookupStore)
	if idemKey != "" && userID != "" && hasLookup {
		existing, found, err := lookupStore.LookupByIdempotencyKey(ctx, idemKey)
		if err != nil {
			return nil, false, err
		}
		if found {
			if existing.UserID != userID || existing.Type != PointShopRedemption || existing.RefID != itemID {
				return nil, false, ErrIdempotencyConflict
			}
			return existing, false, nil
		}
	}

	var item ShopItem
	found := false
	for _, candidate := range catalog {
		if candidate.ID == itemID {
			item = candidate
			found = true
			break
		}
	}
	if !found {
		return nil, false, ErrItemNotFound
	}
	if item.Availability == ShopComingSoon {
		return nil, false, ErrItemUnavailable
	}

	entry, created, err := e.Spend(ctx, SpendRequest{
		UserID:         userID,
		Type:           PointShopRedemption,
		Amount:         item.Cost,
		RefID:          item.ID,
		IdempotencyKey: idemKey,
		MinLevel:       item.MinLevel,
		Message:        item.Name,
	})
	if errors.Is(err, ErrIdempotencyConflict) && idemKey != "" && userID != "" && hasLookup {
		existing, ok, lookupErr := lookupStore.LookupByIdempotencyKey(ctx, idemKey)
		if lookupErr != nil {
			return nil, false, lookupErr
		}
		if ok && existing.UserID == userID && existing.Type == PointShopRedemption && existing.RefID == itemID {
			return existing, false, nil
		}
	}
	return entry, created, err
}

// Summary returns a member's lifetime balance, earned totals, and rolling level.
func (e *Engine) Summary(ctx context.Context, userID string) (WalletSummary, error) {
	e.mu.RLock()
	levels := slices.Clone(e.cfg.Levels)
	windowDays := e.cfg.WindowDays
	store := e.store
	e.mu.RUnlock()
	return store.Summary(ctx, userID, e.now(), windowDays, levels)
}

// Ledger returns a member's filtered point ledger rows, newest first.
func (e *Engine) Ledger(ctx context.Context, userID string, filter LedgerFilter, limit, offset int) ([]LedgerEntry, error) {
	return e.Store().Ledger(ctx, userID, filter, limit, offset)
}

// Leaderboard returns competition-ranked earned Sparks standings for period
// shifted by offset (0 = current, -1 = previous).
func (e *Engine) Leaderboard(ctx context.Context, period Period, offset, limit int) ([]RankedStanding, PeriodWindow, error) {
	now := e.now()
	var window PeriodWindow
	if period == PeriodRolling30d {
		e.mu.RLock()
		windowDays := e.cfg.WindowDays
		e.mu.RUnlock()
		window = rollingWindowWithOffset(windowDays, offset, now)
	} else {
		window = LeaderboardWindow(period, offset, now)
	}
	rows, err := e.Store().Standings(ctx, window, limit)
	if err != nil {
		return nil, window, err
	}
	return rows, window, nil
}
