package gamification

import (
	"maps"
	"slices"
	"strings"
)

// Currency constants matching packages/shared/src/gamification/currency.ts.
const (
	CurrencyName     = "Sparks"
	CurrencySingular = "Spark"
	CurrencyIcon     = "zap"

	// DefaultWindowDays is the rolling window used for level calculation and
	// 30-day leaderboards (30 * 24h ending now).
	DefaultWindowDays = 30
)

// PointType identifies the reason a point ledger entry was created.
type PointType string

const (
	PointArticle            PointType = "ARTICLE"
	PointBattlestationPhoto PointType = "BATTLESTATION_PHOTO"
	PointBotSummon          PointType = "BOT_SUMMON"
	PointBountyPledged      PointType = "BOUNTY_PLEDGED"
	PointBountyReceived     PointType = "BOUNTY_RECEIVED"
	PointBountyRefunded     PointType = "BOUNTY_REFUNDED"
	PointComment            PointType = "COMMENT"
	PointCommentReceived    PointType = "COMMENT_RECEIVED"
	PointEvent              PointType = "EVENT"
	PointFriendAdded        PointType = "FRIEND_ADDED"
	PointGearItem           PointType = "GEAR_ITEM"
	PointGearSetup          PointType = "GEAR_SETUP"
	PointGiveawayTicket     PointType = "GIVEAWAY_TICKET"
	PointLikeGiven          PointType = "LIKE_GIVEN"
	PointLikeReceived       PointType = "LIKE_RECEIVED"
	PointLockInSession      PointType = "LOCK_IN_SESSION"
	PointMarketplaceListing PointType = "MARKETPLACE_LISTING"
	PointProfileQuestion    PointType = "PROFILE_QUESTION"
	PointProject            PointType = "PROJECT"
	PointPrompt             PointType = "PROMPT"
	PointReportAccepted     PointType = "REPORT_ACCEPTED"
	PointShopRedemption     PointType = "SHOP_REDEMPTION"
	PointShortPost          PointType = "SHORT_POST"
	PointTodoCompleted      PointType = "TODO_COMPLETED"
	PointTodoCreated        PointType = "TODO_CREATED"
	PointTransferReceived   PointType = "TRANSFER_RECEIVED"
	PointTransferSent       PointType = "TRANSFER_SENT"
	PointWhoopDaily         PointType = "WHOOP_DAILY"
	PointWhoopDailyWinner   PointType = "WHOOP_DAILY_WINNER"
)

var defaultPointValues = map[PointType]int{
	PointArticle:            100,
	PointBattlestationPhoto: 5,
	PointBotSummon:          0,
	PointBountyPledged:      0,
	PointBountyReceived:     0,
	PointBountyRefunded:     0,
	PointComment:            3,
	PointCommentReceived:    4,
	PointEvent:              10,
	PointFriendAdded:        5,
	PointGearItem:           2,
	PointGearSetup:          20,
	PointGiveawayTicket:     0,
	PointLikeGiven:          1,
	PointLikeReceived:       2,
	PointLockInSession:      5,
	PointMarketplaceListing: 10,
	PointProfileQuestion:    3,
	PointProject:            20,
	PointPrompt:             10,
	PointReportAccepted:     10,
	PointShopRedemption:     0,
	PointShortPost:          5,
	PointTodoCompleted:      2,
	PointTodoCreated:        1,
	PointTransferReceived:   0,
	PointTransferSent:       0,
	PointWhoopDaily:         0,
	PointWhoopDailyWinner:   5,
}

var pointTypeLabels = map[PointType]string{
	PointArticle:            "Published an article",
	PointBattlestationPhoto: "Added a battlestation photo",
	PointBotSummon:          "Bot summon",
	PointBountyPledged:      "Bounty pledge",
	PointBountyReceived:     "Bounty paid",
	PointBountyRefunded:     "Bounty refunded",
	PointComment:            "Commented",
	PointCommentReceived:    "Received a comment",
	PointEvent:              "Created an event",
	PointFriendAdded:        "Added a friend",
	PointGearItem:           "Added gear",
	PointGearSetup:          "Published a gear setup",
	PointGiveawayTicket:     "Giveaway ticket",
	PointLikeGiven:          "Reacted",
	PointLikeReceived:       "Received a reaction",
	PointLockInSession:      "Lock-in session",
	PointMarketplaceListing: "Marketplace listing",
	PointProfileQuestion:    "Answered a profile question",
	PointProject:            "Published a project",
	PointPrompt:             "Shared a prompt",
	PointReportAccepted:     "Report accepted",
	PointShopRedemption:     "Shop redemption",
	PointShortPost:          "Published a post",
	PointTodoCompleted:      "Completed a to-do",
	PointTodoCreated:        "Created a to-do",
	PointTransferReceived:   "Gift received",
	PointTransferSent:       "Gift sent",
	PointWhoopDaily:         "WHOOP day",
	PointWhoopDailyWinner:   "Won the daily WHOOP ranking",
}

// DefaultPointValues returns a copy of the Tinkerer Club Sparks award map.
func DefaultPointValues() map[PointType]int {
	return maps.Clone(defaultPointValues)
}

// PointValue returns the default Sparks amount for a [PointType].
func PointValue(t PointType) int {
	return defaultPointValues[t]
}

// PointTypeLabel returns the human-readable ledger label for a [PointType].
func PointTypeLabel(t PointType) string {
	if label, ok := pointTypeLabels[t]; ok {
		return label
	}
	return string(t)
}

// IsNonEarningType reports whether a positive ledger row of type t merely moved
// Sparks between wallets and therefore must NOT count toward levels or earned
// leaderboards (matches NON_EARNING_POINT_TYPES in points.ts).
func IsNonEarningType(t PointType) bool {
	switch t {
	case PointTransferReceived, PointBountyRefunded, PointBountyReceived:
		return true
	default:
		return false
	}
}

// IsEarningEntry reports whether an entry with type t and points counts as
// earned Sparks for levels and leaderboards.
func IsEarningEntry(t PointType, points int) bool {
	return points > 0 && !IsNonEarningType(t)
}

// IsSpendType reports whether t represents a Sparks spend out of a wallet.
func IsSpendType(t PointType) bool {
	switch t {
	case PointBotSummon, PointShopRedemption, PointGiveawayTicket, PointBountyPledged:
		return true
	default:
		return false
	}
}

// IsReceivedType reports whether t represents wallet inflows from transfers or
// bounties (matches RECEIVED_POINT_TYPES in sparks-ledger.ts).
func IsReceivedType(t PointType) bool {
	switch t {
	case PointTransferReceived, PointBountyReceived, PointBountyRefunded:
		return true
	default:
		return false
	}
}

// AwardsReactionPoints reports whether a reaction by actorID on content owned
// by contentAuthorID awards Sparks (self-reactions never earn points).
func AwardsReactionPoints(actorID, contentAuthorID string) bool {
	return actorID != "" && contentAuthorID != "" && actorID != contentAuthorID
}

// AwardsCreatorEngagementPoints reports whether engagement by actorID on
// contentType owned by contentAuthorID awards creator engagement Sparks.
func AwardsCreatorEngagementPoints(actorID, contentAuthorID, contentType string) bool {
	if !AwardsReactionPoints(actorID, contentAuthorID) {
		return false
	}
	switch contentType {
	case "ARTICLE", "GEAR_ITEM", "GEAR_SETUP", "SHORT":
		return true
	default:
		return false
	}
}

// ShopAvailability indicates whether a shop item can be redeemed automatically,
// manually, or is not yet open.
type ShopAvailability string

const (
	ShopAvailable  ShopAvailability = "AVAILABLE"
	ShopManual     ShopAvailability = "MANUAL"
	ShopComingSoon ShopAvailability = "COMING_SOON"
)

// ShopItem represents an item in the Sparks shop catalog.
type ShopItem struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Description  string           `json:"description"`
	Category     string           `json:"category"`
	Icon         string           `json:"icon"`
	Cost         int              `json:"cost"`
	MinLevel     int              `json:"minLevel"`
	Availability ShopAvailability `json:"availability"`
}

// BlockReason describes why a member cannot currently redeem a [ShopItem].
type BlockReason string

const (
	BlockNone                BlockReason = ""
	BlockNotAvailable        BlockReason = "NOT_AVAILABLE"
	BlockLevelRequired       BlockReason = "LEVEL_REQUIRED"
	BlockInsufficientBalance BlockReason = "INSUFFICIENT_BALANCE"
)

var defaultShopCatalog = []ShopItem{
	{
		ID: "kitze-call-30", Name: "30-minute call with Kitze",
		Description: "Book focused time to talk through whatever you are building.",
		Category:    "Perks from Kitze", Icon: "phone-call", Cost: 2400, MinLevel: 7, Availability: ShopManual,
	},
	{
		ID: "kitze-product-free", Name: "100% off code for one of Kitze's products",
		Description: "Get one of Kitze’s products completely free.",
		Category:    "Perks from Kitze", Icon: "gift", Cost: 2000, MinLevel: 6, Availability: ShopManual,
	},
	{
		ID: "merch-discount", Name: "Merch discount code",
		Description: "Get a discount code for official merch.",
		Category:    "Perks from Kitze", Icon: "shirt", Cost: 300, MinLevel: 3, Availability: ShopManual,
	},
	{
		ID: "pin-post-24h", Name: "Pin your post to the top of the timeline for 24h",
		Description: "Keep your post at the top of the timeline for a full day.",
		Category:    "Visibility", Icon: "pin", Cost: 700, MinLevel: 6, Availability: ShopComingSoon,
	},
	{
		ID: "feature-product-24h", Name: "Feature your product at the top of the Shipping page for 24h",
		Description: "Put your launch in front of everyone visiting Shipping.",
		Category:    "Visibility", Icon: "rocket", Cost: 900, MinLevel: 6, Availability: ShopComingSoon,
	},
	{
		ID: "weekly-recap-spotlight", Name: "Spotlight in the weekly recap email",
		Description: "Get a dedicated spot in the weekly community recap.",
		Category:    "Visibility", Icon: "mail", Cost: 600, MinLevel: 5, Availability: ShopComingSoon,
	},
	{
		ID: "ai-image", Name: "Generate an AI image (per image)",
		Description: "Create one image with the club’s AI image tools.",
		Category:    "AI", Icon: "image", Cost: 40, MinLevel: 3, Availability: ShopComingSoon,
	},
	{
		ID: "ai-thread-call", Name: "Summon the AI bot in a thread (per call)",
		Description: "Invite the club AI bot to help in one thread.",
		Category:    "AI", Icon: "bot", Cost: 25, MinLevel: 2, Availability: ShopComingSoon,
	},
	{
		ID: "giveaway-entry", Name: "Extra giveaway entry",
		Description: "Add one extra entry to an eligible giveaway.",
		Category:    "Giveaways", Icon: "ticket", Cost: 200, MinLevel: 2, Availability: ShopComingSoon,
	},
	{
		ID: "name-tag-30d", Name: "Name tag next to your name (30 days)",
		Description: "Show a custom tag next to your name for 30 days.",
		Category:    "Identity", Icon: "tag", Cost: 350, MinLevel: 4, Availability: ShopComingSoon,
	},
	{
		ID: "project-badge-30d", Name: "Carry your favourite project as a badge next to your name (30 days)",
		Description: "Show your favourite project beside your name for 30 days.",
		Category:    "Identity", Icon: "badge", Cost: 500, MinLevel: 5, Availability: ShopComingSoon,
	},
	{
		ID: "profile-accent", Name: "Custom profile accent",
		Description: "Add a custom colour accent to your profile.",
		Category:    "Identity", Icon: "palette", Cost: 400, MinLevel: 4, Availability: ShopComingSoon,
	},
	{
		ID: "boost-post", Name: "Boost a fellow member's post",
		Description: "Give another member’s post extra community visibility.",
		Category:    "Social", Icon: "trending-up", Cost: 250, MinLevel: 4, Availability: ShopComingSoon,
	},
}

// ShopCatalog returns a copy of the Tinkerer Club Sparks shop catalog.
func ShopCatalog() []ShopItem {
	return slices.Clone(defaultShopCatalog)
}

// ShopItemByID looks up a shop item in the canonical catalog by ID.
func ShopItemByID(id string) (ShopItem, bool) {
	for _, item := range defaultShopCatalog {
		if item.ID == id {
			return item, true
		}
	}
	return ShopItem{}, false
}

// RedemptionBlockReason returns the reason a member with balance and level
// cannot redeem item, or [BlockNone] if redemption is allowed.
func RedemptionBlockReason(balance, level int, item ShopItem) BlockReason {
	if item.Availability == ShopComingSoon {
		return BlockNotAvailable
	}
	if level < item.MinLevel {
		return BlockLevelRequired
	}
	if balance < item.Cost {
		return BlockInsufficientBalance
	}
	return BlockNone
}

// GiftGreeting is a preset message template for DM point gifts.
type GiftGreeting struct {
	ID      string `json:"id"`
	Icon    string `json:"icon"`
	Label   string `json:"label"`
	Message string `json:"message"`
}

// PointReward is a fixed-cost reward gift for posts, comments, and event chat.
type PointReward struct {
	ID      string `json:"id"`
	Icon    string `json:"icon"`
	Label   string `json:"label"`
	Cost    int    `json:"cost"`
	Message string `json:"message"`
	Tone    string `json:"tone"`
}

var defaultGiftGreetings = []GiftGreeting{
	{ID: "thanks", Icon: "🙏", Label: "Thank you", Message: "Thank you for your help!"},
	{ID: "laugh", Icon: "😂", Label: "Made me laugh", Message: "You really made me laugh!"},
	{ID: "day", Icon: "☀️", Label: "Made my day", Message: "You made my day!"},
	{ID: "brilliant", Icon: "💡", Label: "Brilliant", Message: "That was a brilliant idea!"},
	{ID: "shipped", Icon: "🚀", Label: "Nice shipping", Message: "Love what you shipped!"},
	{ID: "inspired", Icon: "✨", Label: "Inspiring", Message: "You inspired me to keep building!"},
	{ID: "cheers", Icon: "🎉", Label: "Congrats", Message: "Congratulations — well deserved!"},
	{ID: "coffee", Icon: "☕", Label: "Coffee on me", Message: "A little thank-you for your time!"},
	{ID: "awesome", Icon: "🙌", Label: "You're awesome", Message: "Thanks for being awesome!"},
	{ID: "welcome", Icon: "👋", Label: "Welcome", Message: "Glad you're here!"},
	{ID: "legend", Icon: "🏆", Label: "Legend", Message: "You're a legend!"},
}

var defaultPointRewards = []PointReward{
	{ID: "bronze", Icon: "🥉", Label: "Bronze", Cost: 5, Message: "Thanks for sharing this!", Tone: "bronze"},
	{ID: "silver", Icon: "🥈", Label: "Silver", Cost: 10, Message: "This was really helpful!", Tone: "silver"},
	{ID: "gold", Icon: "🥇", Label: "Gold", Cost: 25, Message: "You made my day!", Tone: "gold"},
	{ID: "lol", Icon: "🤣", Label: "LOL", Cost: 5, Message: "You really made me laugh!", Tone: "gold"},
	{ID: "lmao", Icon: "🤣", Label: "LMAO", Cost: 10, Message: "I cannot stop laughing!", Tone: "silver"},
	{ID: "rofl-lmao", Icon: "🤣", Label: "ROFL LMAO", Cost: 15, Message: "You have me rolling on the floor laughing!", Tone: "gold"},
	{ID: "omfg", Icon: "😱", Label: "OMFG", Cost: 15, Message: "OMFG. This is unreal!", Tone: "gold"},
	{ID: "super-like", Icon: "👍", Label: "Super thumbs up", Cost: 10, Message: "This deserves a super thumbs up!", Tone: "silver"},
	{ID: "mind-blown", Icon: "🤯", Label: "Mind blown", Cost: 15, Message: "This completely blew my mind!", Tone: "silver"},
	{ID: "brilliant", Icon: "💡", Label: "Brilliant", Cost: 10, Message: "What a brilliant idea!", Tone: "gold"},
	{ID: "legendary", Icon: "👑", Label: "Legendary", Cost: 25, Message: "This is legendary work!", Tone: "gold"},
}

// GiftGreetings returns a copy of the canonical DM gift greetings.
func GiftGreetings() []GiftGreeting {
	return slices.Clone(defaultGiftGreetings)
}

// PointRewards returns a copy of the canonical post/comment reward presets.
func PointRewards() []PointReward {
	return slices.Clone(defaultPointRewards)
}

// ResolveGiftGreeting resolves a preset DM gift greeting by ID, including
// "custom:<icon>" greetings.
func ResolveGiftGreeting(id string) (GiftGreeting, bool) {
	if strings.HasPrefix(id, "custom:") {
		icon := strings.TrimPrefix(id, "custom:")
		if icon != "" && icon == strings.TrimSpace(icon) && len(icon) <= 32 {
			return GiftGreeting{ID: id, Icon: icon, Label: "Custom", Message: ""}, true
		}
		return GiftGreeting{}, false
	}
	for _, g := range defaultGiftGreetings {
		if g.ID == id {
			return g, true
		}
	}
	return GiftGreeting{}, false
}

// PointRewardByID looks up a fixed-cost reward preset by ID.
func PointRewardByID(id string) (PointReward, bool) {
	for _, r := range defaultPointRewards {
		if r.ID == id {
			return r, true
		}
	}
	return PointReward{}, false
}
