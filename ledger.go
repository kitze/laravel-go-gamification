package gamification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/bits"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// Sentinel errors returned by [LedgerStore] and [Engine] operations.
var (
	ErrInvalidUser             = errors.New("gamification: user ID is required")
	ErrInvalidAmount           = errors.New("gamification: amount must be positive")
	ErrSelfTransfer            = errors.New("gamification: cannot gift Sparks to yourself")
	ErrInsufficientBalance     = errors.New("gamification: insufficient Sparks balance")
	ErrLevelRequired           = errors.New("gamification: member level is too low")
	ErrItemNotFound            = errors.New("gamification: shop item not found")
	ErrItemUnavailable         = errors.New("gamification: shop item is not available")
	ErrIdempotencyConflict     = errors.New("gamification: idempotency key already used with different parameters")
	ErrGiftLimitExceeded       = errors.New("gamification: gift limit exceeded")
	ErrPartialTransferReversal = errors.New("gamification: cannot partially reverse a transfer")
	ErrInvalidMetadata         = errors.New("gamification: unsupported metadata value")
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

type idempotencyLookupStore interface {
	LookupByIdempotencyKey(ctx context.Context, key string) (*LedgerEntry, bool, error)
}

type userTotals struct {
	balance     int
	earnedTotal int
}

type senderDayKey struct {
	senderID string
	dayStart int64
}

type dailyGiftStats struct {
	sentTotal int
	count     int
	byTarget  map[string]int
}

// MemoryStore is a concurrency-safe in-memory [LedgerStore] implementation
// suitable for single-node apps, prototypes, and tests.
type MemoryStore struct {
	mu                 sync.RWMutex
	now                func() time.Time
	nextID             uint64
	entries            []*LedgerEntry
	entriesByUser      map[string][]*LedgerEntry
	totalsByUser       map[string]userTotals
	dailyGiftsBySender map[senderDayKey]*dailyGiftStats
	byIdemKey          map[string]*LedgerEntry
	giftsByKey         map[giftIdemKey]*giftRecord
	giftsByTransferID  map[string]giftIdemKey
}

type giftIdemKey struct {
	senderID  string
	requestID string
}

type giftRecord struct {
	req    GiftRequest
	result GiftResult
}

// NewMemoryStore creates an empty, thread-safe in-memory [LedgerStore].
func NewMemoryStore(opts ...func(*MemoryStore)) *MemoryStore {
	s := &MemoryStore{
		now:                func() time.Time { return time.Now().UTC() },
		entriesByUser:      make(map[string][]*LedgerEntry),
		totalsByUser:       make(map[string]userTotals),
		dailyGiftsBySender: make(map[senderDayKey]*dailyGiftStats),
		byIdemKey:          make(map[string]*LedgerEntry),
		giftsByKey:         make(map[giftIdemKey]*giftRecord),
		giftsByTransferID:  make(map[string]giftIdemKey),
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

// LookupByIdempotencyKey returns a cloned entry for key if present.
func (s *MemoryStore) LookupByIdempotencyKey(ctx context.Context, key string) (*LedgerEntry, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if key == "" {
		return nil, false, nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	entry, ok := s.byIdemKey[key]
	if !ok {
		return nil, false, nil
	}
	cp := cloneLedgerEntry(entry)
	return &cp, true, nil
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
	meta, err := cloneAndValidateMeta(req.Meta)
	if err != nil {
		return nil, false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	if req.IdempotencyKey != "" {
		if existing, ok := s.byIdemKey[req.IdempotencyKey]; ok {
			if existing.UserID != req.UserID || existing.Type != req.Type || existing.Points != req.Points || existing.RefID != req.RefID {
				return nil, false, ErrIdempotencyConflict
			}
			cp := cloneLedgerEntry(existing)
			return &cp, false, nil
		}
	}

	if s.wouldOverflowUserTotalsLocked(req.UserID, req.Type, req.Points) {
		return nil, false, fmt.Errorf("%w: ledger total overflow", ErrInvalidAmount)
	}

	entry := &LedgerEntry{
		ID:             s.nextEntryIDLocked("pt"),
		UserID:         req.UserID,
		Type:           req.Type,
		TypeLabel:      PointTypeLabel(req.Type),
		Points:         req.Points,
		RefID:          req.RefID,
		IdempotencyKey: req.IdempotencyKey,
		Meta:           meta,
		CreatedAt:      s.resolveTimeLocked(req.CreatedAt),
	}
	s.appendEntryLocked(entry)
	if req.IdempotencyKey != "" {
		s.byIdemKey[req.IdempotencyKey] = entry
	}
	cp := cloneLedgerEntry(entry)
	return &cp, true, nil
}

// RemoveByRef deletes ledger rows linked to refID (optionally filtered to types)
// and returns the number of removed entries.
//
// Transfer entries are treated as inseparable double-entry transactions:
// attempting to reverse only one leg of a transfer fails with
// [ErrPartialTransferReversal]. If reversing the matched entries would leave
// any affected wallet with a negative balance, the entire operation is rejected
// with [ErrInsufficientBalance] and the ledger remains unchanged.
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

	if err := ctx.Err(); err != nil {
		return 0, err
	}

	var matched []*LedgerEntry
	hasMatchedTransferLeg := false
	hasUnmatchedTransferLeg := false
	for _, entry := range s.entries {
		if entry.RefID != refID {
			continue
		}
		isTransferLeg := entry.Type == PointTransferSent || entry.Type == PointTransferReceived
		matchesType := typeSet == nil
		if !matchesType {
			_, matchesType = typeSet[entry.Type]
		}
		if matchesType {
			matched = append(matched, entry)
			if isTransferLeg {
				hasMatchedTransferLeg = true
			}
		} else if isTransferLeg {
			hasUnmatchedTransferLeg = true
		}
	}

	if hasMatchedTransferLeg && hasUnmatchedTransferLeg {
		return 0, ErrPartialTransferReversal
	}
	if len(matched) == 0 {
		return 0, nil
	}

	removedSet := make(map[*LedgerEntry]struct{}, len(matched))
	affectedUsers := make(map[string]struct{})
	affectedGiftDays := make(map[senderDayKey]struct{})
	for _, entry := range matched {
		removedSet[entry] = struct{}{}
		affectedUsers[entry.UserID] = struct{}{}
		if entry.Type == PointTransferSent {
			dk := senderDayKey{
				senderID: entry.UserID,
				dayStart: startOfUTCDay(entry.CreatedAt).Unix(),
			}
			affectedGiftDays[dk] = struct{}{}
		}
	}

	// Validate resulting wallet balances and totals for every affected user
	// before mutating any state.
	newTotals := make(map[string]userTotals, len(affectedUsers))
	for uid := range affectedUsers {
		totals, err := computeUserTotalsExcluding(s.entriesByUser[uid], removedSet)
		if err != nil {
			return 0, err
		}
		newTotals[uid] = totals
	}

	if err := ctx.Err(); err != nil {
		return 0, err
	}

	// Commit phase: apply all deletions and index updates atomically.
	kept := s.entries[:0]
	for _, entry := range s.entries {
		if _, rm := removedSet[entry]; rm {
			if entry.IdempotencyKey != "" {
				delete(s.byIdemKey, entry.IdempotencyKey)
			}
			if entry.Type == PointTransferSent || entry.Type == PointTransferReceived {
				if gk, ok := s.giftsByTransferID[entry.RefID]; ok {
					delete(s.giftsByKey, gk)
					delete(s.giftsByTransferID, entry.RefID)
				}
			}
			continue
		}
		kept = append(kept, entry)
	}
	for i := len(kept); i < len(s.entries); i++ {
		s.entries[i] = nil
	}
	s.entries = kept

	for uid := range affectedUsers {
		userEntries := s.entriesByUser[uid]
		userKept := userEntries[:0]
		for _, entry := range userEntries {
			if _, rm := removedSet[entry]; !rm {
				userKept = append(userKept, entry)
			}
		}
		for i := len(userKept); i < len(userEntries); i++ {
			userEntries[i] = nil
		}
		if len(userKept) == 0 {
			delete(s.entriesByUser, uid)
			delete(s.totalsByUser, uid)
		} else {
			s.entriesByUser[uid] = userKept
			s.totalsByUser[uid] = newTotals[uid]
		}
	}

	for dk := range affectedGiftDays {
		s.rebuildDailyGiftStatsLocked(dk)
	}

	return len(matched), nil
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
	sentMeta, err := cloneAndValidateMeta(req.Meta)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	transferID := ""
	var gk giftIdemKey
	if req.RequestID != "" {
		gk = giftIdemKey{senderID: req.SenderID, requestID: req.RequestID}
		transferID = fmt.Sprintf("gift:%s:%s", escapeKeyPart(req.SenderID), escapeKeyPart(req.RequestID))
		if prev, ok := s.giftsByKey[gk]; ok {
			if prev.req.SenderID != req.SenderID ||
				prev.req.RecipientID != req.RecipientID ||
				prev.req.Amount != req.Amount ||
				prev.req.PresetID != req.PresetID ||
				prev.req.Message != req.Message ||
				prev.req.TargetKind != req.TargetKind ||
				prev.req.TargetID != req.TargetID {
				return nil, ErrIdempotencyConflict
			}
			res := cloneGiftResult(prev.result)
			res.Replayed = true
			return &res, nil
		}
	}

	now := s.resolveTimeLocked(req.CreatedAt)

	if limits.MaxPerGift > 0 && req.Amount > limits.MaxPerGift {
		return nil, fmt.Errorf("%w: exceeds max per gift (%d)", ErrGiftLimitExceeded, limits.MaxPerGift)
	}

	dk := senderDayKey{
		senderID: req.SenderID,
		dayStart: startOfUTCDay(now).Unix(),
	}
	if limits.DailyLimit > 0 || limits.DailyPerTargetLimit > 0 || limits.DailyCountLimit > 0 {
		var sentToday, sentTodayToTarget, countToday int
		if stats, ok := s.dailyGiftsBySender[dk]; ok {
			sentToday = stats.sentTotal
			countToday = stats.count
			sentTodayToTarget = stats.byTarget[req.RecipientID]
		}
		if limits.DailyCountLimit > 0 && countToday >= limits.DailyCountLimit {
			return nil, fmt.Errorf("%w: daily gift count limit (%d) reached", ErrGiftLimitExceeded, limits.DailyCountLimit)
		}
		if limits.DailyLimit > 0 && (sentToday >= limits.DailyLimit || req.Amount > limits.DailyLimit-sentToday) {
			return nil, fmt.Errorf("%w: daily gift limit (%d) exceeded", ErrGiftLimitExceeded, limits.DailyLimit)
		}
		if limits.DailyPerTargetLimit > 0 && (sentTodayToTarget >= limits.DailyPerTargetLimit || req.Amount > limits.DailyPerTargetLimit-sentTodayToTarget) {
			return nil, fmt.Errorf("%w: daily per-recipient limit (%d) exceeded", ErrGiftLimitExceeded, limits.DailyPerTargetLimit)
		}
	}

	balance := s.balanceLocked(req.SenderID)
	if balance < req.Amount {
		return nil, ErrInsufficientBalance
	}
	if s.wouldOverflowUserTotalsLocked(req.RecipientID, PointTransferReceived, req.Amount) {
		return nil, fmt.Errorf("%w: recipient balance overflow", ErrInvalidAmount)
	}

	if transferID == "" {
		transferID = s.nextEntryIDLocked("gift")
	}

	sentKey := transferID + ":sent"
	recvKey := transferID + ":received"
	if _, exists := s.byIdemKey[sentKey]; exists {
		return nil, ErrIdempotencyConflict
	}
	if _, exists := s.byIdemKey[recvKey]; exists {
		return nil, ErrIdempotencyConflict
	}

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
		Meta:           sentMeta,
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
		Meta:           cloneMeta(sentMeta),
		CreatedAt:      now,
	}

	s.appendEntryLocked(sentEntry)
	s.appendEntryLocked(recvEntry)
	s.recordDailyGiftLocked(dk, req.RecipientID, req.Amount)
	s.byIdemKey[sentKey] = sentEntry
	s.byIdemKey[recvKey] = recvEntry

	result := GiftResult{
		TransferID:     transferID,
		Replayed:       false,
		SenderEntry:    cloneLedgerEntry(sentEntry),
		RecipientEntry: cloneLedgerEntry(recvEntry),
		SenderBalance:  balance - req.Amount,
	}
	if req.RequestID != "" {
		storedReq := req
		storedReq.Meta = nil
		s.giftsByKey[gk] = &giftRecord{
			req:    storedReq,
			result: cloneGiftResult(result),
		}
		s.giftsByTransferID[transferID] = gk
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
	meta, err := cloneAndValidateMeta(req.Meta)
	if err != nil {
		return nil, false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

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
		Meta:           meta,
		CreatedAt:      now,
	}
	s.appendEntryLocked(entry)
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

	if err := ctx.Err(); err != nil {
		return WalletSummary{}, err
	}

	now := s.resolveTimeLocked(at)
	rolling := RollingWindow(windowDays, now)

	userEntries := s.entriesByUser[userID]
	totals := s.totalsByUser[userID]
	earned30d := 0
	for _, entry := range userEntries {
		if IsEarningEntry(entry.Type, entry.Points) && rolling.Contains(entry.CreatedAt) {
			earned30d = addIntSat(earned30d, entry.Points)
		}
	}

	progress := ProgressForXPIn(levels, earned30d)
	return WalletSummary{
		UserID:      userID,
		Balance:     totals.balance,
		EarnedTotal: totals.earnedTotal,
		Earned30d:   earned30d,
		Level:       progress.Level,
		Progress:    progress,
		HasEvents:   len(userEntries) > 0,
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

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	userEntries := s.entriesByUser[userID]
	matched := make([]*LedgerEntry, 0, len(userEntries))
	// Walk newest-first so ties in CreatedAt preserve reverse insertion order.
	for i := len(userEntries) - 1; i >= 0; i-- {
		entry := userEntries[i]
		if !matchesLedgerFilter(entry, filter) {
			continue
		}
		matched = append(matched, entry)
	}

	// Ensure strict descending CreatedAt order (stable preserves reverse insertion order).
	slices.SortStableFunc(matched, func(a, b *LedgerEntry) int {
		return b.CreatedAt.Compare(a.CreatedAt)
	})

	if offset < 0 {
		offset = 0
	}
	if offset >= len(matched) {
		return []LedgerEntry{}, nil
	}
	end := len(matched)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}

	page := make([]LedgerEntry, end-offset)
	for i, entry := range matched[offset:end] {
		page[i] = cloneLedgerEntry(entry)
	}
	return page, nil
}

// Standings aggregates earned Sparks (excluding non-earning transfer/bounty
// inflows) inside window and returns competition-ranked standings.
func (s *MemoryStore) Standings(ctx context.Context, window PeriodWindow, limit int) ([]RankedStanding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	totals := make(map[string]int)
	for _, entry := range s.entries {
		if !IsEarningEntry(entry.Type, entry.Points) {
			continue
		}
		if !window.Contains(entry.CreatedAt) {
			continue
		}
		totals[entry.UserID] = addIntSat(totals[entry.UserID], entry.Points)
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

func (s *MemoryStore) appendEntryLocked(entry *LedgerEntry) {
	s.entries = append(s.entries, entry)
	s.entriesByUser[entry.UserID] = append(s.entriesByUser[entry.UserID], entry)
	totals := s.totalsByUser[entry.UserID]
	totals.balance = addIntSat(totals.balance, entry.Points)
	if IsEarningEntry(entry.Type, entry.Points) {
		totals.earnedTotal = addIntSat(totals.earnedTotal, entry.Points)
	}
	s.totalsByUser[entry.UserID] = totals
}

func (s *MemoryStore) recordDailyGiftLocked(dk senderDayKey, recipientID string, amount int) {
	stats, ok := s.dailyGiftsBySender[dk]
	if !ok {
		stats = &dailyGiftStats{byTarget: make(map[string]int)}
		s.dailyGiftsBySender[dk] = stats
	}
	stats.sentTotal = addIntSat(stats.sentTotal, amount)
	stats.count++
	stats.byTarget[recipientID] = addIntSat(stats.byTarget[recipientID], amount)
}

func (s *MemoryStore) rebuildDailyGiftStatsLocked(dk senderDayKey) {
	dayStart := time.Unix(dk.dayStart, 0).UTC()
	dayEnd := dayStart.AddDate(0, 0, 1)
	var stats *dailyGiftStats
	for _, entry := range s.entriesByUser[dk.senderID] {
		if entry.Type != PointTransferSent {
			continue
		}
		if entry.CreatedAt.Before(dayStart) || !entry.CreatedAt.Before(dayEnd) {
			continue
		}
		amt := -entry.Points
		if amt <= 0 {
			continue
		}
		if stats == nil {
			stats = &dailyGiftStats{byTarget: make(map[string]int)}
		}
		stats.sentTotal = addIntSat(stats.sentTotal, amt)
		stats.count++
		stats.byTarget[entry.CounterpartyID] = addIntSat(stats.byTarget[entry.CounterpartyID], amt)
	}
	if stats == nil {
		delete(s.dailyGiftsBySender, dk)
	} else {
		s.dailyGiftsBySender[dk] = stats
	}
}

func computeUserTotalsExcluding(entries []*LedgerEntry, excluded map[*LedgerEntry]struct{}) (userTotals, error) {
	var posHi, posLo, negHi, negLo uint64
	var earnedTotal int
	earnedOverflow := false

	for _, entry := range entries {
		if _, rm := excluded[entry]; rm {
			continue
		}
		if entry.Points >= 0 {
			var carry uint64
			posLo, carry = bits.Add64(posLo, uint64(entry.Points), 0)
			posHi += carry
			if IsEarningEntry(entry.Type, entry.Points) {
				if earnedTotal > math.MaxInt-entry.Points {
					earnedOverflow = true
				} else {
					earnedTotal += entry.Points
				}
			}
		} else {
			mag := uint64(-(entry.Points + 1)) + 1
			var carry uint64
			negLo, carry = bits.Add64(negLo, mag, 0)
			negHi += carry
		}
	}

	if posHi < negHi || (posHi == negHi && posLo < negLo) {
		return userTotals{}, fmt.Errorf("%w: reversal would make wallet balance negative", ErrInsufficientBalance)
	}
	diffLo, borrow := bits.Sub64(posLo, negLo, 0)
	diffHi := posHi - negHi - borrow
	if diffHi > 0 || diffLo > uint64(math.MaxInt) || earnedOverflow {
		return userTotals{}, fmt.Errorf("%w: reversal would overflow wallet balance", ErrInvalidAmount)
	}
	return userTotals{
		balance:     int(diffLo),
		earnedTotal: earnedTotal,
	}, nil
}

func (s *MemoryStore) balanceLocked(userID string) int {
	return s.totalsByUser[userID].balance
}

func (s *MemoryStore) wouldOverflowUserTotalsLocked(userID string, ptType PointType, delta int) bool {
	if delta <= 0 {
		return false
	}
	totals := s.totalsByUser[userID]
	if totals.balance > math.MaxInt-delta {
		return true
	}
	if IsEarningEntry(ptType, delta) && totals.earnedTotal > math.MaxInt-delta {
		return true
	}
	return false
}

func (s *MemoryStore) earnedInWindowLocked(userID string, window PeriodWindow) int {
	total := 0
	for _, entry := range s.entriesByUser[userID] {
		if IsEarningEntry(entry.Type, entry.Points) && window.Contains(entry.CreatedAt) {
			total = addIntSat(total, entry.Points)
		}
	}
	return total
}

func addIntSat(a, b int) int {
	if b > 0 && a > math.MaxInt-b {
		return math.MaxInt
	}
	if b < 0 && a < math.MinInt-b {
		return math.MinInt
	}
	return a + b
}

func escapeKeyPart(s string) string {
	if !strings.ContainsAny(s, "%:") {
		return s
	}
	s = strings.ReplaceAll(s, "%", "%25")
	return strings.ReplaceAll(s, ":", "%3A")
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

func cloneGiftResult(r GiftResult) GiftResult {
	r.SenderEntry = cloneLedgerEntry(&r.SenderEntry)
	r.RecipientEntry = cloneLedgerEntry(&r.RecipientEntry)
	return r
}

func cloneLedgerEntry(e *LedgerEntry) LedgerEntry {
	cp := *e
	if e.Meta != nil {
		cp.Meta = cloneMeta(e.Meta)
	}
	return cp
}

type metaVisitKey struct {
	ptr uintptr
	typ reflect.Type
}

var timeType = reflect.TypeOf(time.Time{})

func cloneMeta(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	cloned, err := cloneAndValidateMeta(src)
	if err != nil {
		// Stored metadata was already validated on ingestion.
		panic(err)
	}
	return cloned
}

func cloneAndValidateMeta(src map[string]any) (map[string]any, error) {
	if src == nil {
		return nil, nil
	}
	visiting := make(map[metaVisitKey]struct{})
	return cloneMetaMap(src, visiting)
}

func cloneMetaMap(src map[string]any, visiting map[metaVisitKey]struct{}) (map[string]any, error) {
	if src == nil {
		return nil, nil
	}
	key := metaVisitKey{ptr: reflect.ValueOf(src).Pointer(), typ: reflect.TypeOf(src)}
	if _, seen := visiting[key]; seen {
		return nil, fmt.Errorf("%w: cyclic map reference", ErrInvalidMetadata)
	}
	visiting[key] = struct{}{}
	defer delete(visiting, key)

	dst := make(map[string]any, len(src))
	for k, v := range src {
		cp, err := cloneMetaValue(v, visiting)
		if err != nil {
			return nil, err
		}
		dst[k] = cp
	}
	return dst, nil
}

func cloneMetaValue(v any, visiting map[metaVisitKey]struct{}) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch val := v.(type) {
	case bool, string,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64,
		time.Time, time.Duration, json.Number, PointType:
		return val, nil
	case []byte:
		return slices.Clone(val), nil
	case json.RawMessage:
		return slices.Clone(val), nil
	case []string:
		return slices.Clone(val), nil
	case map[string]string:
		return maps.Clone(val), nil
	case map[string]any:
		return cloneMetaMap(val, visiting)
	case []any:
		if val == nil {
			return []any(nil), nil
		}
		if len(val) > 0 {
			key := metaVisitKey{ptr: reflect.ValueOf(val).Pointer(), typ: reflect.TypeOf(val)}
			if _, seen := visiting[key]; seen {
				return nil, fmt.Errorf("%w: cyclic slice reference", ErrInvalidMetadata)
			}
			visiting[key] = struct{}{}
			defer delete(visiting, key)
		}
		cp := make([]any, len(val))
		for i, elem := range val {
			c, err := cloneMetaValue(elem, visiting)
			if err != nil {
				return nil, err
			}
			cp[i] = c
		}
		return cp, nil
	}

	rv := reflect.ValueOf(v)
	rt := rv.Type()
	switch rv.Kind() {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.Complex64, reflect.Complex128,
		reflect.String:
		return v, nil

	case reflect.Slice:
		if rv.IsNil() {
			return v, nil
		}
		if rv.Len() > 0 {
			key := metaVisitKey{ptr: rv.Pointer(), typ: rt}
			if _, seen := visiting[key]; seen {
				return nil, fmt.Errorf("%w: cyclic slice reference", ErrInvalidMetadata)
			}
			visiting[key] = struct{}{}
			defer delete(visiting, key)
		}
		cp := reflect.MakeSlice(rt, rv.Len(), rv.Len())
		for i := 0; i < rv.Len(); i++ {
			elem, err := cloneMetaValue(rv.Index(i).Interface(), visiting)
			if err != nil {
				return nil, err
			}
			if elem != nil {
				cp.Index(i).Set(reflect.ValueOf(elem))
			}
		}
		return cp.Interface(), nil

	case reflect.Array:
		cp := reflect.New(rt).Elem()
		for i := 0; i < rv.Len(); i++ {
			elem, err := cloneMetaValue(rv.Index(i).Interface(), visiting)
			if err != nil {
				return nil, err
			}
			if elem != nil {
				cp.Index(i).Set(reflect.ValueOf(elem))
			}
		}
		return cp.Interface(), nil

	case reflect.Map:
		if rv.IsNil() {
			return v, nil
		}
		key := metaVisitKey{ptr: rv.Pointer(), typ: rt}
		if _, seen := visiting[key]; seen {
			return nil, fmt.Errorf("%w: cyclic map reference", ErrInvalidMetadata)
		}
		visiting[key] = struct{}{}
		defer delete(visiting, key)

		cp := reflect.MakeMapWithSize(rt, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			mk, err := cloneMetaValue(iter.Key().Interface(), visiting)
			if err != nil {
				return nil, err
			}
			mv, err := cloneMetaValue(iter.Value().Interface(), visiting)
			if err != nil {
				return nil, err
			}
			var valRV reflect.Value
			if mv == nil {
				valRV = reflect.Zero(rt.Elem())
			} else {
				valRV = reflect.ValueOf(mv)
			}
			cp.SetMapIndex(reflect.ValueOf(mk), valRV)
		}
		return cp.Interface(), nil

	case reflect.Pointer:
		if rv.IsNil() {
			return v, nil
		}
		key := metaVisitKey{ptr: rv.Pointer(), typ: rt}
		if _, seen := visiting[key]; seen {
			return nil, fmt.Errorf("%w: cyclic pointer reference", ErrInvalidMetadata)
		}
		visiting[key] = struct{}{}
		defer delete(visiting, key)

		elem, err := cloneMetaValue(rv.Elem().Interface(), visiting)
		if err != nil {
			return nil, err
		}
		cp := reflect.New(rt.Elem())
		if elem != nil {
			cp.Elem().Set(reflect.ValueOf(elem))
		}
		return cp.Interface(), nil

	case reflect.Struct:
		if rt == timeType {
			return v, nil
		}
		cp := reflect.New(rt).Elem()
		for i := 0; i < rt.NumField(); i++ {
			sf := rt.Field(i)
			if !sf.IsExported() {
				return nil, fmt.Errorf("%w: struct %s has unexported field %s", ErrInvalidMetadata, rt, sf.Name)
			}
			fv, err := cloneMetaValue(rv.Field(i).Interface(), visiting)
			if err != nil {
				return nil, err
			}
			if fv != nil {
				cp.Field(i).Set(reflect.ValueOf(fv))
			}
		}
		return cp.Interface(), nil

	default:
		return nil, fmt.Errorf("%w: %T", ErrInvalidMetadata, v)
	}
}
