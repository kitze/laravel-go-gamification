package gamification

import (
	"math"
	"slices"
)

// LevelInfo describes one rung on the Tinkerer Club XP/Sparks level ladder.
type LevelInfo struct {
	Level     int    `json:"level"`
	Name      string `json:"name"`
	MinPoints int    `json:"minPoints"`
}

// LevelProgress summarizes a member's current level and progress toward the next.
type LevelProgress struct {
	Level         LevelInfo  `json:"level"`
	Next          *LevelInfo `json:"next"`
	XP            int        `json:"xp"`
	EarnedInLevel int        `json:"earnedInLevel"`
	NeededForNext int        `json:"neededForNext"`
	Remaining     int        `json:"remaining"`
	Ratio         float64    `json:"ratio"`
}

// Privilege describes a level-gated club capability.
type Privilege struct {
	ID     string `json:"id"`
	Level  int    `json:"level"`
	Name   string `json:"name"`
	Status string `json:"status"` // "ACTIVE" or "COMING_SOON"
}

// defaultLevels mirrors packages/shared/src/gamification/levels.ts verbatim.
var defaultLevels = []LevelInfo{
	{Level: 1, MinPoints: 0, Name: "Curious"},
	{Level: 2, MinPoints: 25, Name: "Dabbler"},
	{Level: 3, MinPoints: 75, Name: "Tinkerer"},
	{Level: 4, MinPoints: 150, Name: "Maker"},
	{Level: 5, MinPoints: 300, Name: "Builder"},
	{Level: 6, MinPoints: 500, Name: "Hacker"},
	{Level: 7, MinPoints: 800, Name: "Engineer"},
	{Level: 8, MinPoints: 1200, Name: "Architect"},
	{Level: 9, MinPoints: 1800, Name: "Wizard"},
	{Level: 10, MinPoints: 2500, Name: "Legend"},
}

var defaultPrivileges = []Privilege{
	{ID: "bot-summons", Level: 3, Name: "Summon bots with Sparks", Status: "ACTIVE"},
	{ID: "timeline-images", Level: 2, Name: "Post images", Status: "ACTIVE"},
	{ID: "polls", Level: 3, Name: "Create polls", Status: "ACTIVE"},
	{ID: "custom-stickers", Level: 2, Name: "React with custom stickers", Status: "COMING_SOON"},
	{ID: "video-uploads", Level: 3, Name: "Upload videos", Status: "ACTIVE"},
	{ID: "gifs", Level: 3, Name: "Post and reply with GIFs", Status: "ACTIVE"},
	{ID: "start-current", Level: 3, Name: "Start a Current", Status: "COMING_SOON"},
	{ID: "longer-videos", Level: 4, Name: "Longer video uploads", Status: "ACTIVE"},
	{ID: "custom-name-tag", Level: 5, Name: "Custom name tag", Status: "ACTIVE"},
	{ID: "publish-skills", Level: 5, Name: "Publish agent skills", Status: "ACTIVE"},
	{ID: "giveaway-priority", Level: 7, Name: "Priority in giveaways", Status: "ACTIVE"},
}

// LevelsTable returns a copy of the canonical 10-level Tinkerer Club curve.
func LevelsTable() []LevelInfo {
	return slices.Clone(defaultLevels)
}

// LevelForXP returns the highest [LevelInfo] reached at xp on the canonical
// Tinkerer Club curve. Negative values clamp to Level 1 ("Curious").
func LevelForXP(xp int) LevelInfo {
	return LevelForXPIn(defaultLevels, xp)
}

// XPForLevel returns the minimum XP threshold for level (1..10) on the
// canonical Tinkerer Club curve, or (0, false) if level is not defined.
func XPForLevel(level int) (int, bool) {
	return XPForLevelIn(defaultLevels, level)
}

// ProgressForXP computes detailed level progress for xp on the canonical
// Tinkerer Club curve (matching levelProgress in levels.ts).
func ProgressForXP(xp int) LevelProgress {
	return ProgressForXPIn(defaultLevels, xp)
}

// LevelForXPIn evaluates xp against a custom sorted level table.
func LevelForXPIn(table []LevelInfo, xp int) LevelInfo {
	if len(table) == 0 {
		return LevelInfo{}
	}
	current := table[0]
	for _, lvl := range table {
		if xp >= lvl.MinPoints {
			current = lvl
		}
	}
	return current
}

// XPForLevelIn looks up the minimum XP for level in a custom level table.
func XPForLevelIn(table []LevelInfo, level int) (int, bool) {
	for _, lvl := range table {
		if lvl.Level == level {
			return lvl.MinPoints, true
		}
	}
	return 0, false
}

// ProgressForXPIn computes [LevelProgress] for xp against a custom level table.
func ProgressForXPIn(table []LevelInfo, xp int) LevelProgress {
	if len(table) == 0 {
		return LevelProgress{XP: xp, Ratio: 1}
	}
	idx := 0
	for i, candidate := range table {
		if xp >= candidate.MinPoints {
			idx = i
		}
	}
	lvl := table[idx]
	var next *LevelInfo
	if idx+1 < len(table) {
		candidate := table[idx+1]
		next = &candidate
	}

	earnedInLevel := max(subIntSat(xp, lvl.MinPoints), 0)
	neededForNext := 0
	remaining := 0
	ratio := 1.0
	if next != nil {
		neededForNext = max(subIntSat(next.MinPoints, lvl.MinPoints), 1)
		remaining = max(subIntSat(next.MinPoints, xp), 0)
		ratio = min(float64(earnedInLevel)/float64(neededForNext), 1.0)
	}

	return LevelProgress{
		Level:         lvl,
		Next:          next,
		XP:            xp,
		EarnedInLevel: earnedInLevel,
		NeededForNext: neededForNext,
		Remaining:     remaining,
		Ratio:         ratio,
	}
}

func subIntSat(a, b int) int {
	if b > 0 && a < math.MinInt+b {
		return math.MinInt
	}
	if b < 0 && a > math.MaxInt+b {
		return math.MaxInt
	}
	return a - b
}

// Privileges returns a copy of the Tinkerer Club level-gated privileges table.
func Privileges() []Privilege {
	return slices.Clone(defaultPrivileges)
}

// HasPrivilege reports whether level unlocks the privilege with id.
func HasPrivilege(level int, id string) bool {
	for _, p := range defaultPrivileges {
		if p.ID == id {
			return level >= p.Level
		}
	}
	return false
}
