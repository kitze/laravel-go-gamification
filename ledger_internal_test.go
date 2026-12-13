package gamification

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"
	"time"
)

func TestPostLockContextCancellationPreventMutation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	store := NewMemoryStore(WithStoreClock(func() time.Time { return now }))

	// Seed initial state so Spend, Transfer, and RemoveByRef would succeed if not canceled.
	if _, _, err := store.Award(context.Background(), AwardRequest{
		UserID:         "alice",
		Type:           PointArticle,
		Points:         200,
		RefID:          "art-1",
		IdempotencyKey: "seed-1",
	}); err != nil {
		t.Fatalf("seed award: %v", err)
	}

	runBlockedOp := func(name string, op func(ctx context.Context) error) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())

		// Hold the exclusive lock so the operation passes its pre-lock ctx check
		// and blocks on s.mu.Lock()/RLock().
		store.mu.Lock()
		started := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			close(started)
			done <- op(ctx)
		}()
		<-started
		// Give the goroutine a brief moment to enter the lock wait queue.
		time.Sleep(15 * time.Millisecond)
		cancel()
		store.mu.Unlock()

		err := <-done
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: got err %v, want context.Canceled", name, err)
		}
	}

	runBlockedOp("Award", func(ctx context.Context) error {
		_, _, err := store.Award(ctx, AwardRequest{
			UserID:         "alice",
			Type:           PointArticle,
			Points:         100,
			IdempotencyKey: "canceled-award",
		})
		return err
	})
	runBlockedOp("Spend", func(ctx context.Context) error {
		_, _, err := store.Spend(ctx, SpendRequest{
			UserID:         "alice",
			Amount:         50,
			IdempotencyKey: "canceled-spend",
		})
		return err
	})
	runBlockedOp("Transfer", func(ctx context.Context) error {
		_, err := store.Transfer(ctx, GiftRequest{
			SenderID:    "alice",
			RecipientID: "bob",
			Amount:      50,
			RequestID:   "canceled-gift",
		}, GiftLimits{})
		return err
	})
	runBlockedOp("RemoveByRef", func(ctx context.Context) error {
		_, err := store.RemoveByRef(ctx, "art-1", nil)
		return err
	})
	runBlockedOp("Summary", func(ctx context.Context) error {
		_, err := store.Summary(ctx, "alice", now, DefaultWindowDays, defaultLevels)
		return err
	})
	runBlockedOp("Ledger", func(ctx context.Context) error {
		_, err := store.Ledger(ctx, "alice", FilterAll, 10, 0)
		return err
	})
	runBlockedOp("Standings", func(ctx context.Context) error {
		_, err := store.Standings(ctx, PeriodWindow{}, 10)
		return err
	})
	runBlockedOp("LookupByIdempotencyKey", func(ctx context.Context) error {
		_, _, err := store.LookupByIdempotencyKey(ctx, "seed-1")
		return err
	})

	// Verify no canceled operation mutated the ledger.
	if len(store.entries) != 1 {
		t.Fatalf("entries len = %d, want 1 (canceled op mutated store)", len(store.entries))
	}
	sum, err := store.Summary(context.Background(), "alice", now, DefaultWindowDays, defaultLevels)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if sum.Balance != 200 || sum.EarnedTotal != 200 {
		t.Fatalf("alice summary mutated: %+v", sum)
	}
}

func TestMemoryStoreAggregateConsistencyRandomized(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	store := NewMemoryStore(WithStoreClock(func() time.Time { return now }))
	ctx := context.Background()

	rng := rand.New(rand.NewPCG(42, 99))
	users := []string{"u0", "u1", "u2", "u3", "u4"}
	var refs []string

	for step := 0; step < 300; step++ {
		u := users[rng.IntN(len(users))]
		op := rng.IntN(4)
		switch op {
		case 0: // Award
			ref := "ref-" + string(rune('a'+rng.IntN(20)))
			pts := 1 + rng.IntN(100)
			if _, _, err := store.Award(ctx, AwardRequest{
				UserID:    u,
				Type:      PointShortPost,
				Points:    pts,
				RefID:     ref,
				CreatedAt: now.Add(time.Duration(step) * time.Minute),
			}); err == nil {
				refs = append(refs, ref)
			}
		case 1: // Transfer
			other := users[(rng.IntN(len(users)-1)+1)%len(users)]
			if other == u {
				other = users[0]
				if other == u {
					other = users[1]
				}
			}
			amt := 1 + rng.IntN(40)
			res, err := store.Transfer(ctx, GiftRequest{
				SenderID:    u,
				RecipientID: other,
				Amount:      amt,
				CreatedAt:   now.Add(time.Duration(step) * time.Minute),
			}, GiftLimits{DailyLimit: 500, DailyCountLimit: 20})
			if err == nil {
				refs = append(refs, res.TransferID)
			}
		case 2: // Spend
			amt := 1 + rng.IntN(50)
			_, _, _ = store.Spend(ctx, SpendRequest{
				UserID:    u,
				Amount:    amt,
				CreatedAt: now.Add(time.Duration(step) * time.Minute),
			})
		case 3: // Reverse random ref
			if len(refs) > 0 {
				ref := refs[rng.IntN(len(refs))]
				_, _ = store.RemoveByRef(ctx, ref, nil)
			}
		}

		// Compare cached aggregates against full recomputation from s.entries.
		expectedBal := make(map[string]int)
		expectedEarned := make(map[string]int)
		expectedCounts := make(map[string]int)
		for _, e := range store.entries {
			expectedBal[e.UserID] += e.Points
			if IsEarningEntry(e.Type, e.Points) {
				expectedEarned[e.UserID] += e.Points
			}
			expectedCounts[e.UserID]++
		}
		for _, uid := range users {
			got := store.totalsByUser[uid]
			if got.balance != expectedBal[uid] || got.earnedTotal != expectedEarned[uid] {
				t.Fatalf("step %d user %s: cached=%+v, recomputed=(bal=%d, earned=%d)",
					step, uid, got, expectedBal[uid], expectedEarned[uid])
			}
			if got.balance < 0 {
				t.Fatalf("step %d user %s went negative: %d", step, uid, got.balance)
			}
			if len(store.entriesByUser[uid]) != expectedCounts[uid] {
				t.Fatalf("step %d user %s: entriesByUser=%d, want %d",
					step, uid, len(store.entriesByUser[uid]), expectedCounts[uid])
			}
		}
	}
}
