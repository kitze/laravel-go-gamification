package gamification

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"
)

// Sentinel errors returned by [LedgerStore] and [Engine] operations.
var (
	ErrInvalidUser         = errors.New("gamification: user ID is required")
	ErrInvalidAmount       = errors.New("gamification: amount must be positive")
	ErrSelfTransfer        = errors.New("gamification: cannot gift Sparks to yourself")
	ErrInsufficientBalance = errors.New("gamification: insufficient Sparks balance")
	ErrLevelRequired       = errors.New("gamification: member level is too low")
	ErrItemNotFound        = errors.New("gamification: shop item not found")
	ErrItemUnavailable     = errors.New("gamification: shop item is not available")
	ErrIdempotencyConflict = errors.New("gamification: idempotency key already used with different parameters")
	ErrGiftLimitExceeded   = errors.New("gamification: gift limit exceeded")
)

// LedgerFilter selects a slice of a member's point ledger, matching
// SPARKS_LEDGER_FILTERS in sparks-ledger.ts.
type LedgerFilter string

const (
	FilterAll      LedgerFilter = "all"
	FilterEarned   LedgerFilter = "earned"
	FilterSpent    LedgerFilter = "spent"
	FilterSent     LedgerFilter = "sent"
	FilterReceived LedgerFilter = "received"
)

// LedgerEntry is one immutable row in the Sparks point ledger.
type LedgerEntry struct {
	ID             string         `json:"id"`
	UserID         string         `json:"userId"`
	Type           PointType      `json:"type"`
	TypeLabel      string         `json:"typeLabel"`
	Points         int            `json:"points"`
	RefID          string         `json:"refId,omitempty"`
	IdempotencyKey string         `json:"idempotencyKey,omitempty"`
	CounterpartyID string         `json:"counterpartyId,omitempty"`
	PresetID       string         `json:"presetId,omitempty"`
	Message        string         `json:"message,omitempty"`
	Meta           map[string]any `json:"meta,omitempty"`
	CreatedAt      time.Time      `json:"createdAt"`
}

// AwardRequest describes a Sparks/XP credit to record in the ledger.
type AwardRequest struct {
	UserID         string
	Type           PointType
	Points         int
	RefID          string
	IdempotencyKey string
	Meta           map[string]any
	CreatedAt      time.Time // defaults to now
}

// GiftLimits configures optional transfer safety caps enforced atomically on
// every point gift. Zero disables a given cap.
type GiftLimits struct {
	MaxPerGift          int
	DailyLimit          int
	DailyPerTargetLimit int
	DailyCountLimit     int
}

// GiftRequest describes a Sparks transfer from one member to another.
type GiftRequest struct {
	SenderID    string
	RecipientID string
	Amount      int
	PresetID    string
	Message     string
	RequestID   string // idempotency key scoped per sender
	TargetKind  string // e.g. "dm", "post", "comment", "eventChat"
	TargetID    string
	Meta        map[string]any
	CreatedAt   time.Time // defaults to now
}

// GiftResult is returned when a point gift succeeds (or replays idempotently).
type GiftResult struct {
	TransferID     string      `json:"transferId"`
	Replayed       bool        `json:"replayed"`
	SenderEntry    LedgerEntry `json:"senderEntry"`
	RecipientEntry LedgerEntry `json:"recipientEntry"`
	SenderBalance  int         `json:"senderBalance"`
}

// SpendRequest describes a Sparks debit (shop redemption, bot summon, giveaway
// ticket, bounty pledge, etc.).
type SpendRequest struct {
	UserID         string
	Type           PointType // defaults to PointShopRedemption
	Amount         int       // positive Sparks amount to debit
	RefID          string
	IdempotencyKey string
	MinLevel       int         // optional rolling-window level gate
	Levels         []LevelInfo // level curve used when MinLevel > 0 (defaults to LevelsTable)
	WindowDays     int         // rolling window days for MinLevel check (defaults to 30)
	Message        string
	Meta           map[string]any
	CreatedAt      time.Time // defaults to now
}

// WalletSummary combines a member's lifetime spendable balance, all-time earned
// Sparks, and rolling-window earned XP/level (matching getMemberPointSummary).
type WalletSummary struct {
	UserID      string        `json:"userId"`
	Balance     int           `json:"balance"`
	EarnedTotal int           `json:"earnedTotal"`
	Earned30d   int           `json:"earned30d"`
	Level       LevelInfo     `json:"level"`
	Progress    LevelProgress `json:"progress"`
	HasEvents   bool          `json:"hasEvents"`
}

// LedgerStore defines the atomic persistence contract for Sparks awards,
// reversals, point gifts, spends/redemptions, and leaderboard queries.
type LedgerStore interface {
	Award(ctx context.Context, req AwardRequest) (*LedgerEntry, bool, error)
	RemoveByRef(ctx context.Context, refID string, types []PointType) (int, error)
	Transfer(ctx context.Context, req GiftRequest, limits GiftLimits) (*GiftResult, error)
	Spend(ctx context.Context, req SpendRequest) (*LedgerEntry, bool, error)
	Summary(ctx context.Context, userID string, at time.Time, windowDays int, levels []LevelInfo) (WalletSummary, error)
	Ledger(ctx context.Context, userID string, filter LedgerFilter, limit, offset int) ([]LedgerEntry, error)
	Standings(ctx context.Context, window PeriodWindow, limit int) ([]RankedStanding, error)
}

// MemoryStore is a concurrency-safe in-memory [LedgerStore] implementation
// suitable for single-node apps, prototypes, and tests.
type MemoryStore struct {
	mu          sync.RWMutex
	now         func() time.Time
	nextID      uint64
	entries     []*LedgerEntry
	byIdemKey   map[string]*LedgerEntry
	giftsByKey  map[string]*giftRecord
	giftHistory []giftHistoryItem
}

type giftRecord struct {
	req    GiftRequest
	result GiftResult
}

type giftHistoryItem struct {
	senderID    string
	recipientID string
	amount      int
	createdAt   time.Time
}

// NewMemoryStore creates an empty, thread-safe in-memory [LedgerStore].
func NewMemoryStore(opts ...func(*MemoryStore)) *MemoryStore {
	s := &MemoryStore{
		now:        func() time.Time { return time.Now().UTC() },
		byIdemKey:  make(map[string]*LedgerEntry),
		giftsByKey: make(map[string]*giftRecord),
	}
	for _, fn := range opts {
		if fn != nil {
			fn(s)
		}
	}
	return s
}

// WithStoreClock overrides the clock used by [MemoryStore] when request
// timestamps are zero.
func WithStoreClock(fn func() time.Time) func(*MemoryStore) {
	return func(s *MemoryStore) {
		if fn != nil {
			s.now = fn
		}
	}
}

func (s *MemoryStore) nextEntryIDLocked(prefix string) string {
	s.nextID++
	return fmt.Sprintf("%s-%d", prefix, s.nextID)
}

func (s *MemoryStore) resolveTimeLocked(t time.Time) time.Time {
	if !t.IsZero() {
		return t.UTC()
	}
	return s.now().UTC()
}

// Award atomically records a positive point award, deduplicating on
// IdempotencyKey so retries never double-award.
func (s *MemoryStore) Award(ctx context.Context, req AwardRequest) (*LedgerEntry, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if req.UserID == "" {
		return nil, false, ErrInvalidUser
	}
	if req.Points <= 0 {
		return nil, false, ErrInvalidAmount
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if req.IdempotencyKey != "" {
		if existing, ok := s.byIdemKey[req.IdempotencyKey]; ok {
			if existing.UserID != req.UserID || existing.Type != req.Type || existing.Points != req.Points {
				return nil, false, ErrIdempotencyConflict
			}
			cp := cloneLedgerEntry(existing)
			return &cp, false, nil
		}
	}

	entry := &LedgerEntry{
		ID:             s.nextEntryIDLocked("pt"),
		UserID:         req.UserID,
		Type:           req.Type,
		TypeLabel:      PointTypeLabel(req.Type),
		Points:         req.Points,
		RefID:          req.RefID,
		IdempotencyKey: req.IdempotencyKey,
		Meta:           maps.Clone(req.Meta),
		CreatedAt:      s.resolveTimeLocked(req.CreatedAt),
	}
	s.entries = append(s.entries, entry)
	if req.IdempotencyKey != "" {
		s.byIdemKey[req.IdempotencyKey] = entry
	}
	cp := cloneLedgerEntry(entry)
	return &cp, true, nil
}

// RemoveByRef deletes ledger rows linked to refID (optionally filtered to types)
// and returns the number of removed entries.
func (s *MemoryStore) RemoveByRef(ctx context.Context, refID string, types []PointType) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if refID == "" {
		return 0, nil
	}

	var typeSet map[PointType]struct{}
	if len(types) > 0 {
		typeSet = make(map[PointType]struct{}, len(types))
		for _, t := range types {
			typeSet[t] = struct{}{}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	removed := 0
	kept := s.entries[:0]
	for _, entry := range s.entries {
		matchesType := typeSet == nil
		if !matchesType {
			_, matchesType = typeSet[entry.Type]
		}
		if entry.RefID == refID && matchesType {
			if entry.IdempotencyKey != "" {
				delete(s.byIdemKey, entry.IdempotencyKey)
			}
			removed++
			continue
		}
		kept = append(kept, entry)
	}
	// Nil out trailing slots to allow GC.
	for i := len(kept); i < len(s.entries); i++ {
		s.entries[i] = nil
	}
	s.entries = kept
	return removed, nil
}

// Transfer atomically transfers Sparks between wallets, enforcing balance,
// optional per-gift/daily/per-target limits, and RequestID idempotency.
func (s *MemoryStore) Transfer(ctx context.Context, req GiftRequest, limits GiftLimits) (*GiftResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.SenderID == "" || req.RecipientID == "" {
		return nil, ErrInvalidUser
	}
	if req.SenderID == req.RecipientID {
		return nil, ErrSelfTransfer
	}
	if req.Amount <= 0 {
		return nil, ErrInvalidAmount
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	transferID := ""
	if req.RequestID != "" {
		transferID = fmt.Sprintf("gift:%s:%s", req.SenderID, req.RequestID)
		if prev, ok := s.giftsByKey[transferID]; ok {
			if prev.req.RecipientID != req.RecipientID ||
				prev.req.Amount != req.Amount ||
				prev.req.PresetID != req.PresetID ||
				prev.req.Message != req.Message ||
				prev.req.TargetKind != req.TargetKind ||
				prev.req.TargetID != req.TargetID {
				return nil, ErrIdempotencyConflict
			}
			res := prev.result
			res.Replayed = true
			return &res, nil
		}
	}

	now := s.resolveTimeLocked(req.CreatedAt)

	if limits.MaxPerGift > 0 && req.Amount > limits.MaxPerGift {
		return nil, fmt.Errorf("%w: exceeds max per gift (%d)", ErrGiftLimitExceeded, limits.MaxPerGift)
	}

	if limits.DailyLimit > 0 || limits.DailyPerTargetLimit > 0 || limits.DailyCountLimit > 0 {
		dayStart := startOfUTCDay(now)
		dayEnd := dayStart.AddDate(0, 0, 1)
		sentToday := 0
		sentTodayToTarget := 0
		countToday := 0
		for _, item := range s.giftHistory {
			if item.senderID != req.SenderID {
				continue
			}
			if item.createdAt.Before(dayStart) || !item.createdAt.Before(dayEnd) {
				continue
			}
			sentToday += item.amount
			countToday++
			if item.recipientID == req.RecipientID {
				sentTodayToTarget += item.amount
			}
		}
		if limits.DailyCountLimit > 0 && countToday >= limits.DailyCountLimit {
			return nil, fmt.Errorf("%w: daily gift count limit (%d) reached", ErrGiftLimitExceeded, limits.DailyCountLimit)
		}
		if limits.DailyLimit > 0 && sentToday+req.Amount > limits.DailyLimit {
			return nil, fmt.Errorf("%w: daily gift limit (%d) exceeded", ErrGiftLimitExceeded, limits.DailyLimit)
		}
		if limits.DailyPerTargetLimit > 0 && sentTodayToTarget+req.Amount > limits.DailyPerTargetLimit {
			return nil, fmt.Errorf("%w: daily per-recipient limit (%d) exceeded", ErrGiftLimitExceeded, limits.DailyPerTargetLimit)
		}
	}

	balance := s.balanceLocked(req.SenderID)
	if balance < req.Amount {
		return nil, ErrInsufficientBalance
	}

	if transferID == "" {
		transferID = s.nextEntryIDLocked("gift")
	}

	sentKey := transferID + ":sent"
	recvKey := transferID + ":received"

	sentEntry := &LedgerEntry{
		ID:             s.nextEntryIDLocked("pt"),
		UserID:         req.SenderID,
		Type:           PointTransferSent,
		TypeLabel:      PointTypeLabel(PointTransferSent),
		Points:         -req.Amount,
		RefID:          transferID,
		IdempotencyKey: sentKey,
		CounterpartyID: req.RecipientID,
		PresetID:       req.PresetID,
		Message:        req.Message,
		Meta:           maps.Clone(req.Meta),
		CreatedAt:      now,
	}
	recvEntry := &LedgerEntry{
		ID:             s.nextEntryIDLocked("pt"),
		UserID:         req.RecipientID,
		Type:           PointTransferReceived,
		TypeLabel:      PointTypeLabel(PointTransferReceived),
		Points:         req.Amount,
		RefID:          transferID,
		IdempotencyKey: recvKey,
		CounterpartyID: req.SenderID,
		PresetID:       req.PresetID,
		Message:        req.Message,
		Meta:           maps.Clone(req.Meta),
		CreatedAt:      now,
	}

	s.entries = append(s.entries, sentEntry, recvEntry)
	s.byIdemKey[sentKey] = sentEntry
	s.byIdemKey[recvKey] = recvEntry
	s.giftHistory = append(s.giftHistory, giftHistoryItem{
		senderID:    req.SenderID,
		recipientID: req.RecipientID,
		amount:      req.Amount,
		createdAt:   now,
	})

	result := GiftResult{
		TransferID:     transferID,
		Replayed:       false,
		SenderEntry:    cloneLedgerEntry(sentEntry),
		RecipientEntry: cloneLedgerEntry(recvEntry),
		SenderBalance:  balance - req.Amount,
	}
	if req.RequestID != "" {
		s.giftsByKey[transferID] = &giftRecord{
			req:    req,
			result: result,
		}
	}
	return &result, nil
}

// Spend atomically debits Sparks from a member's wallet, validating balance,
// optional MinLevel against rolling-window earned XP, and IdempotencyKey.
func (s *MemoryStore) Spend(ctx context.Context, req SpendRequest) (*LedgerEntry, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if req.UserID == "" {
		return nil, false, ErrInvalidUser
	}
	if req.Amount <= 0 {
		return nil, false, ErrInvalidAmount
	}
	ptType := req.Type
	if ptType == "" {
		ptType = PointShopRedemption
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if req.IdempotencyKey != "" {
		if existing, ok := s.byIdemKey[req.IdempotencyKey]; ok {
			if existing.UserID != req.UserID ||
				existing.Type != ptType ||
				existing.Points != -req.Amount ||
				existing.RefID != req.RefID {
				return nil, false, ErrIdempotencyConflict
			}
			cp := cloneLedgerEntry(existing)
			return &cp, false, nil
		}
	}

	now := s.resolveTimeLocked(req.CreatedAt)

	if req.MinLevel > 0 {
		windowDays := req.WindowDays
		if windowDays <= 0 {
			windowDays = DefaultWindowDays
		}
		levels := req.Levels
		if len(levels) == 0 {
			levels = defaultLevels
		}
		earned30d := s.earnedInWindowLocked(req.UserID, RollingWindow(windowDays, now))
		if LevelForXPIn(levels, earned30d).Level < req.MinLevel {
			return nil, false, ErrLevelRequired
		}
	}

	if s.balanceLocked(req.UserID) < req.Amount {
		return nil, false, ErrInsufficientBalance
	}

	entry := &LedgerEntry{
		ID:             s.nextEntryIDLocked("pt"),
		UserID:         req.UserID,
		Type:           ptType,
		TypeLabel:      PointTypeLabel(ptType),
		Points:         -req.Amount,
		RefID:          req.RefID,
		IdempotencyKey: req.IdempotencyKey,
		Message:        req.Message,
		Meta:           maps.Clone(req.Meta),
		CreatedAt:      now,
	}
	s.entries = append(s.entries, entry)
	if req.IdempotencyKey != "" {
		s.byIdemKey[req.IdempotencyKey] = entry
	}
	cp := cloneLedgerEntry(entry)
	return &cp, true, nil
}

// Summary computes a member's spendable balance, all-time earned total,
// rolling-window earned XP, and derived level/progress.
func (s *MemoryStore) Summary(ctx context.Context, userID string, at time.Time, windowDays int, levels []LevelInfo) (WalletSummary, error) {
	if err := ctx.Err(); err != nil {
		return WalletSummary{}, err
	}
	if userID == "" {
		return WalletSummary{}, ErrInvalidUser
	}
	if windowDays <= 0 {
		windowDays = DefaultWindowDays
	}
	if len(levels) == 0 {
		levels = defaultLevels
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	now := s.resolveTimeLocked(at)
	rolling := RollingWindow(windowDays, now)

	var balance, earnedTotal, earned30d int
	hasEvents := false
	for _, entry := range s.entries {
		if entry.UserID != userID {
			continue
		}
		hasEvents = true
		balance += entry.Points
		if IsEarningEntry(entry.Type, entry.Points) {
			earnedTotal += entry.Points
			if rolling.Contains(entry.CreatedAt) {
				earned30d += entry.Points
			}
		}
	}

	progress := ProgressForXPIn(levels, earned30d)
	return WalletSummary{
		UserID:      userID,
		Balance:     balance,
		EarnedTotal: earnedTotal,
		Earned30d:   earned30d,
		Level:       progress.Level,
		Progress:    progress,
		HasEvents:   hasEvents,
	}, nil
}

// Ledger returns a member's filtered point ledger rows, newest first.
func (s *MemoryStore) Ledger(ctx context.Context, userID string, filter LedgerFilter, limit, offset int) ([]LedgerEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if userID == "" {
		return nil, ErrInvalidUser
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	matched := make([]LedgerEntry, 0)
	// Walk newest-first so ties in CreatedAt preserve reverse insertion order.
	for i := len(s.entries) - 1; i >= 0; i-- {
		entry := s.entries[i]
		if entry.UserID != userID {
			continue
		}
		if !matchesLedgerFilter(entry, filter) {
			continue
		}
		matched = append(matched, cloneLedgerEntry(entry))
	}

	// Ensure strict descending CreatedAt order (stable preserves reverse insertion order).
	slices.SortStableFunc(matched, func(a, b LedgerEntry) int {
		return b.CreatedAt.Compare(a.CreatedAt)
	})

	if offset < 0 {
		offset = 0
	}
	if offset >= len(matched) {
		return []LedgerEntry{}, nil
	}
	matched = matched[offset:]
	if limit > 0 && len(matched) > limit {
		matched = matched[:limit]
	}
	return matched, nil
}

// Standings aggregates earned Sparks (excluding non-earning transfer/bounty
// inflows) inside window and returns competition-ranked standings.
func (s *MemoryStore) Standings(ctx context.Context, window PeriodWindow, limit int) ([]RankedStanding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	totals := make(map[string]int)
	for _, entry := range s.entries {
		if !IsEarningEntry(entry.Type, entry.Points) {
			continue
		}
		if !window.Contains(entry.CreatedAt) {
			continue
		}
		totals[entry.UserID] += entry.Points
	}

	rows := make([]Standing, 0, len(totals))
	for userID, pts := range totals {
		if pts > 0 {
			rows = append(rows, Standing{UserID: userID, Points: pts})
		}
	}

	ranked := RankStandings(rows)
	if limit > 0 && len(ranked) > limit {
		ranked = ranked[:limit]
	}
	return ranked, nil
}

func (s *MemoryStore) balanceLocked(userID string) int {
	total := 0
	for _, entry := range s.entries {
		if entry.UserID == userID {
			total += entry.Points
		}
	}
	return total
}

func (s *MemoryStore) earnedInWindowLocked(userID string, window PeriodWindow) int {
	total := 0
	for _, entry := range s.entries {
		if entry.UserID != userID {
			continue
		}
		if IsEarningEntry(entry.Type, entry.Points) && window.Contains(entry.CreatedAt) {
			total += entry.Points
		}
	}
	return total
}

func matchesLedgerFilter(entry *LedgerEntry, filter LedgerFilter) bool {
	switch filter {
	case FilterEarned:
		return IsEarningEntry(entry.Type, entry.Points)
	case FilterSpent:
		return IsSpendType(entry.Type)
	case FilterSent:
		return entry.Type == PointTransferSent
	case FilterReceived:
		return IsReceivedType(entry.Type)
	default:
		return true
	}
}

func cloneLedgerEntry(e *LedgerEntry) LedgerEntry {
	cp := *e
	if e.Meta != nil {
		cp.Meta = maps.Clone(e.Meta)
	}
	return cp
}
