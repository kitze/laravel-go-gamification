package gamification

import (
	"math"
	"slices"
	"time"
)

// BadgeCategory groups collectible achievements.
type BadgeCategory string

const (
	CategoryFoundation BadgeCategory = "Foundation"
	CategoryPublishing BadgeCategory = "Publishing"
	CategoryCommunity  BadgeCategory = "Community"
	CategoryMaker      BadgeCategory = "Maker"
	CategoryExplorer   BadgeCategory = "Explorer"
	CategoryMastery    BadgeCategory = "Mastery"
)

// BadgeMetric names a member statistic evaluated by badge definitions.
type BadgeMetric string

const (
	MetricArticles          BadgeMetric = "articles"
	MetricComments          BadgeMetric = "comments"
	MetricEventsHosted      BadgeMetric = "eventsHosted"
	MetricEventsJoined      BadgeMetric = "eventsJoined"
	MetricFriends           BadgeMetric = "friends"
	MetricGames             BadgeMetric = "games"
	MetricGitHubCommits     BadgeMetric = "githubCommits"
	MetricInterests         BadgeMetric = "interests"
	MetricIsGamer           BadgeMetric = "isGamer"
	MetricLevel             BadgeMetric = "level"
	MetricLikesGiven        BadgeMetric = "likesGiven"
	MetricLikesReceived     BadgeMetric = "likesReceived"
	MetricMemberNumber      BadgeMetric = "memberNumber"
	MetricPosts             BadgeMetric = "posts"
	MetricProfileCompletion BadgeMetric = "profileCompletion"
	MetricProjects          BadgeMetric = "projects"
	MetricRank              BadgeMetric = "rank"
	MetricReplies           BadgeMetric = "replies"
	MetricRepos             BadgeMetric = "repos"
	MetricStack             BadgeMetric = "stack"
)

// BadgeStats maps [BadgeMetric] names to a member's numeric values.
// For lower-is-better metrics ([MetricRank] and [MetricMemberNumber]), values
// must be > 0 to qualify so an unset zero never accidentally awards a badge.
type BadgeStats map[BadgeMetric]int

// BadgeDefinition defines a single collectible achievement.
type BadgeDefinition struct {
	Category    BadgeCategory `json:"category"`
	Key         string        `json:"key"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Metric      BadgeMetric   `json:"metric"`
	Threshold   int           `json:"threshold"`
}

// EvaluatedBadge combines a [BadgeDefinition] with a member's progress and
// unlock timestamp.
type EvaluatedBadge struct {
	BadgeDefinition
	AssetPath string     `json:"assetPath"`
	Earned    bool       `json:"earned"`
	EarnedAt  *time.Time `json:"earnedAt"`
	Progress  int        `json:"progress"` // 0..100
}

// BadgeEvaluation summarizes a full badge pass for a member.
type BadgeEvaluation struct {
	Badges      []EvaluatedBadge  `json:"badges"`
	NewlyEarned []BadgeDefinition `json:"newlyEarned"`
	EarnedCount int               `json:"earnedCount"`
	TotalCount  int               `json:"totalCount"`
}

// defaultBadges mirrors the exact 50 collectible Tinkerer Club achievements.
var defaultBadges = []BadgeDefinition{
	// Foundation (9)
	{CategoryFoundation, "first-post", "First spark", "Publish your first post.", MetricPosts, 1},
	{CategoryFoundation, "first-comment", "Join the thread", "Write your first comment.", MetricComments, 1},
	{CategoryFoundation, "first-like", "Good signal", "Give your first like.", MetricLikesGiven, 1},
	{CategoryFoundation, "first-friend", "Better together", "Make your first friend.", MetricFriends, 1},
	{CategoryFoundation, "first-interest", "Find your people", "Add your first interest.", MetricInterests, 1},
	{CategoryFoundation, "profile-25", "Getting started", "Complete 25% of your profile.", MetricProfileCompletion, 25},
	{CategoryFoundation, "profile-50", "Halfway there", "Complete 50% of your profile.", MetricProfileCompletion, 50},
	{CategoryFoundation, "profile-75", "Almost known", "Complete 75% of your profile.", MetricProfileCompletion, 75},
	{CategoryFoundation, "profile-100", "Fully wired", "Complete every profile step.", MetricProfileCompletion, 100},

	// Publishing (8)
	{CategoryPublishing, "posts-5", "Warm keyboard", "Publish 5 posts.", MetricPosts, 5},
	{CategoryPublishing, "posts-10", "Regular signal", "Publish 10 posts.", MetricPosts, 10},
	{CategoryPublishing, "posts-25", "Field notes", "Publish 25 posts.", MetricPosts, 25},
	{CategoryPublishing, "posts-50", "Community voice", "Publish 50 posts.", MetricPosts, 50},
	{CategoryPublishing, "posts-100", "Centurion author", "Publish 100 posts.", MetricPosts, 100},
	{CategoryPublishing, "first-article", "Long form", "Publish your first article.", MetricArticles, 1},
	{CategoryPublishing, "articles-5", "Columnist", "Publish 5 articles.", MetricArticles, 5},
	{CategoryPublishing, "replies-10", "Thread weaver", "Write 10 nested replies.", MetricReplies, 10},

	// Community (8)
	{CategoryCommunity, "likes-given-10", "Generous eye", "Give 10 likes.", MetricLikesGiven, 10},
	{CategoryCommunity, "likes-received-10", "Resonance", "Receive 10 likes.", MetricLikesReceived, 10},
	{CategoryCommunity, "likes-received-50", "Crowd favorite", "Receive 50 likes.", MetricLikesReceived, 50},
	{CategoryCommunity, "likes-received-100", "Signal boost", "Receive 100 likes.", MetricLikesReceived, 100},
	{CategoryCommunity, "friends-5", "Small circle", "Make 5 friends.", MetricFriends, 5},
	{CategoryCommunity, "friends-15", "Connector", "Make 15 friends.", MetricFriends, 15},
	{CategoryCommunity, "friends-50", "Club fixture", "Make 50 friends.", MetricFriends, 50},
	{CategoryCommunity, "first-event", "Count me in", "Join your first event.", MetricEventsJoined, 1},

	// Maker (8)
	{CategoryMaker, "events-5", "Show up", "Join 5 events.", MetricEventsJoined, 5},
	{CategoryMaker, "first-host", "Gathering maker", "Host your first event.", MetricEventsHosted, 1},
	{CategoryMaker, "first-project", "Out of the shed", "Showcase your first project.", MetricProjects, 1},
	{CategoryMaker, "projects-3", "Workbench", "Showcase 3 projects.", MetricProjects, 3},
	{CategoryMaker, "projects-10", "Portfolio power", "Showcase 10 projects.", MetricProjects, 10},
	{CategoryMaker, "first-repo", "Open source", "Showcase your first repository.", MetricRepos, 1},
	{CategoryMaker, "repos-5", "Code shelf", "Showcase 5 repositories.", MetricRepos, 5},
	{CategoryMaker, "stack-5", "Toolbelt", "Add 5 tools to your tech and AI stack.", MetricStack, 5},

	// Explorer (8)
	{CategoryExplorer, "commits-7", "Seven-day shipper", "Sync 7 GitHub contributions.", MetricGitHubCommits, 7},
	{CategoryExplorer, "commits-100", "Commit current", "Sync 100 GitHub contributions.", MetricGitHubCommits, 100},
	{CategoryExplorer, "commits-365", "Daily builder", "Sync 365 GitHub contributions.", MetricGitHubCommits, 365},
	{CategoryExplorer, "interests-5", "Curious mind", "Pick 5 interests.", MetricInterests, 5},
	{CategoryExplorer, "interests-15", "Renaissance tinkerer", "Pick 15 interests.", MetricInterests, 15},
	{CategoryExplorer, "gamer", "Player one", "Turn on your gaming profile.", MetricIsGamer, 1},
	{CategoryExplorer, "games-5", "Party ready", "Add 5 multiplayer games.", MetricGames, 5},
	{CategoryExplorer, "games-10", "Game library", "Add 10 multiplayer games.", MetricGames, 10},

	// Mastery (9)
	{CategoryMastery, "level-2", "Dabbler", "Reach level 2.", MetricLevel, 2},
	{CategoryMastery, "level-3", "Tinkerer", "Reach level 3.", MetricLevel, 3},
	{CategoryMastery, "level-5", "Builder", "Reach level 5.", MetricLevel, 5},
	{CategoryMastery, "level-7", "Engineer", "Reach level 7.", MetricLevel, 7},
	{CategoryMastery, "level-10", "Legend", "Reach level 10.", MetricLevel, 10},
	{CategoryMastery, "top-10", "Top ten", "Reach the all-time top 10.", MetricRank, 10},
	{CategoryMastery, "top-3", "On the podium", "Reach the all-time top 3.", MetricRank, 3},
	{CategoryMastery, "rank-1", "Club champion", "Reach first place all-time.", MetricRank, 1},
	{CategoryMastery, "early-100", "Founding hundred", "Join among the first 100 members.", MetricMemberNumber, 100},
}

// DefaultBadges returns a copy of all 50 Tinkerer Club badge definitions.
func DefaultBadges() []BadgeDefinition {
	return slices.Clone(defaultBadges)
}

// BadgeByKey looks up a canonical badge definition by key.
func BadgeByKey(key string) (BadgeDefinition, bool) {
	for _, b := range defaultBadges {
		if b.Key == key {
			return b, true
		}
	}
	return BadgeDefinition{}, false
}

func isLowerBetterMetric(metric BadgeMetric) bool {
	return metric == MetricRank || metric == MetricMemberNumber
}

// Qualifies reports whether stats satisfies badge's threshold.
func Qualifies(badge BadgeDefinition, stats BadgeStats) bool {
	if badge.Threshold <= 0 {
		return false
	}
	val, ok := stats[badge.Metric]
	if isLowerBetterMetric(badge.Metric) {
		return ok && val > 0 && val <= badge.Threshold
	}
	return val >= badge.Threshold
}

// BadgeProgress computes integer percentage progress (0..100) for badge given stats.
func BadgeProgress(badge BadgeDefinition, stats BadgeStats) int {
	if badge.Threshold <= 0 {
		return 0
	}
	if isLowerBetterMetric(badge.Metric) {
		if Qualifies(badge, stats) {
			return 100
		}
		return 0
	}
	val := stats[badge.Metric]
	if val <= 0 {
		return 0
	}
	if val >= badge.Threshold {
		return 100
	}
	pct := int(math.Round((float64(val) / float64(badge.Threshold)) * 100))
	return min(max(pct, 0), 99)
}

// EvaluateBadges evaluates all defs against stats and any alreadyEarned badge
// timestamps (key -> earnedAt), identifying newly unlocked badges without
// revoking previously earned badges.
func EvaluateBadges(defs []BadgeDefinition, stats BadgeStats, alreadyEarned map[string]time.Time) BadgeEvaluation {
	badges := make([]EvaluatedBadge, 0, len(defs))
	newlyEarned := make([]BadgeDefinition, 0)
	earnedCount := 0

	for _, def := range defs {
		qual := Qualifies(def, stats)
		prevTime, wasEarned := alreadyEarned[def.Key]
		earned := wasEarned || qual
		var earnedAt *time.Time
		if wasEarned {
			ts := prevTime.UTC()
			earnedAt = &ts
		} else if qual {
			newlyEarned = append(newlyEarned, def)
		}
		if earned {
			earnedCount++
		}
		progress := BadgeProgress(def, stats)
		if wasEarned && progress < 100 {
			progress = 100
		}
		badges = append(badges, EvaluatedBadge{
			BadgeDefinition: def,
			AssetPath:       "/badges/achievements/" + def.Key + ".png",
			Earned:          earned,
			EarnedAt:        earnedAt,
			Progress:        progress,
		})
	}

	return BadgeEvaluation{
		Badges:      badges,
		NewlyEarned: newlyEarned,
		EarnedCount: earnedCount,
		TotalCount:  len(defs),
	}
}
