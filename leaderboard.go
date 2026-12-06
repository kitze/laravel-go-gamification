package gamification

import (
	"cmp"
	"math"
	"slices"
	"sort"
	"time"
)

// Period identifies a leaderboard time window.
type Period string

const (
	PeriodToday      Period = "today"
	PeriodWeek       Period = "week"
	PeriodMonth      Period = "month"
	PeriodAll        Period = "all"
	PeriodRolling30d Period = "30d"
)

// RecapCadence identifies a closed community recap window.
type RecapCadence string

const (
	RecapDaily   RecapCadence = "daily"
	RecapWeekly  RecapCadence = "weekly"
	RecapMonthly RecapCadence = "monthly"
)

// PeriodWindow describes an optional [Start, End) (or rolling (Start, End])
// UTC time boundary for leaderboard aggregation. Nil Start and End represent
// an unbounded all-time window.
type PeriodWindow struct {
	Start          *time.Time `json:"windowStart"`
	End            *time.Time `json:"windowEnd"`
	StartExclusive bool       `json:"-"`
	EndInclusive   bool       `json:"-"`
}

// Contains reports whether t falls within w.
func (w PeriodWindow) Contains(t time.Time) bool {
	u := t.UTC()
	if w.Start != nil {
		if w.StartExclusive {
			if !u.After(*w.Start) {
				return false
			}
		} else if u.Before(*w.Start) {
			return false
		}
	}
	if w.End != nil {
		if w.EndInclusive {
			if u.After(*w.End) {
				return false
			}
		} else if !u.Before(*w.End) {
			return false
		}
	}
	return true
}

// RollingWindow returns a rolling N*24h window ending at at: (at - N*24h, at],
// matching rollingWindowStart in Tinkerer Club (pure UTC calendar/instant arithmetic, no DST).
func RollingWindow(days int, at time.Time) PeriodWindow {
	if days <= 0 {
		return PeriodWindow{}
	}
	end := at.UTC()
	start := shiftUTCDays(end, -days)
	return PeriodWindow{
		Start:          &start,
		End:            &end,
		StartExclusive: true,
		EndInclusive:   true,
	}
}

func rollingWindowWithOffset(windowDays, offset int, at time.Time) PeriodWindow {
	if windowDays <= 0 {
		windowDays = DefaultWindowDays
	}
	now := at.UTC()
	if offset < 0 {
		var shiftDays int
		if offset < math.MinInt/windowDays {
			shiftDays = math.MinInt
		} else {
			shiftDays = offset * windowDays
		}
		now = shiftUTCDays(now, shiftDays)
	}
	return RollingWindow(windowDays, now)
}

func shiftUTCDays(t time.Time, days int) time.Time {
	// Use UTC AddDate (exact 24h steps in UTC) while clamping extreme year shifts safely.
	const maxSafeDays = 100_000 * 365 // ~100,000 years
	if days > maxSafeDays {
		days = maxSafeDays
	} else if days < -maxSafeDays {
		days = -maxSafeDays
	}
	return t.UTC().AddDate(0, 0, days)
}

// LeaderboardWindow computes the UTC calendar boundary for period shifted by
// offset (0 = current period, -1 = previous period; positive offsets clamp to 0;
// PeriodAll returns an unbounded window). Weeks begin on Monday UTC, matching
// packages/shared/src/community-recap.ts.
func LeaderboardWindow(period Period, offset int, at time.Time) PeriodWindow {
	now := at.UTC()
	switch period {
	case PeriodAll:
		return PeriodWindow{}
	case PeriodRolling30d:
		return rollingWindowWithOffset(DefaultWindowDays, offset, now)
	}

	steps := min(0, offset)
	switch period {
	case PeriodToday:
		start := startOfUTCDay(now).AddDate(0, 0, steps)
		end := start.AddDate(0, 0, 1)
		return PeriodWindow{Start: &start, End: &end}
	case PeriodWeek:
		start := startOfUTCWeek(now).AddDate(0, 0, steps*7)
		end := start.AddDate(0, 0, 7)
		return PeriodWindow{Start: &start, End: &end}
	case PeriodMonth:
		start := startOfUTCMonth(now).AddDate(0, steps, 0)
		end := start.AddDate(0, 1, 0)
		return PeriodWindow{Start: &start, End: &end}
	default:
		return PeriodWindow{}
	}
}

// ClosedRecapWindow returns the most recently completed UTC recap period before at.
func ClosedRecapWindow(cadence RecapCadence, at time.Time) PeriodWindow {
	now := at.UTC()
	switch cadence {
	case RecapDaily:
		end := startOfUTCDay(now)
		start := end.AddDate(0, 0, -1)
		return PeriodWindow{Start: &start, End: &end}
	case RecapWeekly:
		end := startOfUTCWeek(now)
		start := end.AddDate(0, 0, -7)
		return PeriodWindow{Start: &start, End: &end}
	case RecapMonthly:
		end := startOfUTCMonth(now)
		start := end.AddDate(0, -1, 0)
		return PeriodWindow{Start: &start, End: &end}
	default:
		return PeriodWindow{}
	}
}

func startOfUTCDay(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

// startOfUTCWeek returns Monday 00:00:00 UTC of t's week (weekStartsOn = 1).
func startOfUTCWeek(t time.Time) time.Time {
	day := startOfUTCDay(t)
	weekday := int(day.Weekday())
	// Sunday=0 -> 6 days back; Monday=1 -> 0; Tuesday=2 -> 1; ...
	daysSinceMonday := (weekday + 6) % 7
	return day.AddDate(0, 0, -daysSinceMonday)
}

func startOfUTCMonth(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// Standing pairs a user ID with their earned Sparks total in a window.
type Standing struct {
	UserID string `json:"userId"`
	Points int    `json:"points"`
}

// RankedStanding adds standard competition rank (1, 2, 2, 4) to a [Standing].
type RankedStanding struct {
	UserID string `json:"userId"`
	Points int    `json:"points"`
	Rank   int    `json:"rank"`
}

// RankStandings sorts rows descending by Points (tie-broken ascending by UserID)
// and assigns standard competition ranks (ties share the same rank, next rank
// skips by the tie count), matching competitionRanks in point-leaderboard.ts.
func RankStandings(rows []Standing) []RankedStanding {
	if len(rows) == 0 {
		return []RankedStanding{}
	}
	sorted := slices.Clone(rows)
	slices.SortFunc(sorted, func(a, b Standing) int {
		if c := cmp.Compare(b.Points, a.Points); c != 0 {
			return c
		}
		return cmp.Compare(a.UserID, b.UserID)
	})

	ranked := make([]RankedStanding, len(sorted))
	rank := 0
	for i, row := range sorted {
		if i == 0 || sorted[i-1].Points != row.Points {
			rank = i + 1
		}
		ranked[i] = RankedStanding{
			UserID: row.UserID,
			Points: row.Points,
			Rank:   rank,
		}
	}
	return ranked
}

// RankForUser computes a user's competition rank against a standings snapshot
// in O(log n) using binary search, adjusting if the user's live earnedPoints
// differs from their cached total (matches rankAgainstStandings in
// point-standings.ts).
func RankForUser(standings []Standing, userID string, earnedPoints int) int {
	desc := make([]int, len(standings))
	var ownCached int
	var hasCached bool
	for i, row := range standings {
		desc[i] = row.Points
		if row.UserID == userID {
			ownCached = row.Points
			hasCached = true
		}
	}
	slices.SortFunc(desc, func(a, b int) int { return cmp.Compare(b, a) })

	// Count entries strictly greater than earnedPoints.
	strictlyGreater := sort.Search(len(desc), func(i int) bool {
		return desc[i] <= earnedPoints
	})
	rank := 1 + strictlyGreater
	if hasCached && ownCached > earnedPoints {
		rank--
	}
	return rank
}
