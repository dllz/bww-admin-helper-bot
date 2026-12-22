// Package plugin is the interface between the core bot and optional, group-specific modules.
//
// A plugin adds staff commands in the support group and may run background work.
// It keeps its own data in a key/value store namespaced to the plugin, so it never
// touches the core database schema. Plugins are enabled per deployment with PLUGINS=name,other or PLUGINS=all.
package plugin

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
)

// Plugin is an optional module.
type Plugin interface {
	// Name is the identifier used in PLUGINS.
	Name() string
	// Commands lists the plugin's staff commands (support group and other staff groups only).
	Commands() []Command
	// Init is called once, before Run and before any command.
	Init(h Host)
	// Run does background work until ctx is cancelled. Return nil at once if there is none.
	Run(ctx context.Context) error
}

// Command is one staff command.
type Command struct {
	Name        string // without the slash
	Description string // shown in Telegram's command menu
	Help        string // one line for /help, HTML
	Keywords    string // other words people may search for, e.g. "cancel end"
	AdminOnly   bool
	Confirm     bool // picking it in the command search shows its Help instead of running it at once
	// SupportOnly: it only works in the support group, so other staff groups don't list it.
	SupportOnly bool
	// GameGroup: staff can use it in the group set with /setgroup too, and press the plugin's buttons there.
	// It isn't in that group's "/" menu, and others who use it get no answer.
	GameGroup bool
	Handle    func(ctx context.Context, c *Call)
}

// Call is one use of a command.
type Call struct {
	Msg    *models.Message
	Args   string
	Ticket *Ticket // the ticket whose topic the command was used in, or nil
	// SupportChat is the support group's ID. Staff can use commands in other groups too.
	SupportChat int64
}

// Elsewhere reports whether the command was used in another staff group than the support group. Its
// topics and message IDs mean nothing in the support group, where Post and CreateTopic work.
func (c *Call) Elsewhere() bool { return c.SupportChat != 0 && c.Msg.Chat.ID != c.SupportChat }

// Ticket is what plugins see of a ticket.
type Ticket struct {
	UserID   int64
	ThreadID int
	Name     string
}

// Stats is the part of the Black Werewolf API plugins may use.
type Stats interface {
	PlayerStats(ctx context.Context, userID int64) (*bww.PlayerStats, error)
	Player(ctx context.Context, userID int64) (*bww.Player, error)
	Group(ctx context.Context, chatID int64) (*bww.Group, error)
	// GamesSince counts a group's games per player. It may take a minute or more for long periods.
	GamesSince(ctx context.Context, chatID int64, since time.Time) (*bww.GroupGames, error)
	// LiveGame returns the running game, or nil when there is none. It can be half a minute old.
	LiveGame(ctx context.Context, chatID int64) (*bww.LiveGame, error)
}

// PrivateHandler is implemented by plugins that want to see private messages to the bot
// before they are relayed to the user's ticket. Return true to stop the relay; the plugin then puts the
// message in the ticket itself, see Host.Relay.
type PrivateHandler interface {
	HandlePrivate(ctx context.Context, m *models.Message) bool
}

// CallbackHandler is implemented by plugins that put buttons on their messages.
// HandleCallback runs when someone presses one; the text it returns is shown to them as a short notice.
type CallbackHandler interface {
	HandleCallback(ctx context.Context, c *Callback) string
}

// GroupHandler is implemented by plugins that want to see ordinary messages staff send in the support
// group outside ticket topics, or in another staff group. Return true if the message was for the plugin.
type GroupHandler interface {
	HandleGroup(ctx context.Context, m *models.Message) bool
}

// PinHandler is implemented by plugins that want to know when someone pins a message in a group other than
// the support group. Telegram doesn't tell bots about pins by other bots; see Host.PinnedMessage for those.
type PinHandler interface {
	HandlePinned(ctx context.Context, chatID int64, pinned *models.Message)
}

// FormHolder is implemented by plugins that ask people questions and take their next message as the answer.
type FormHolder interface {
	// OpenForm says what someone is filling in, like "the form for a special", or "" if nothing.
	// staff is for forms in the staff groups, otherwise it's about their private chat.
	OpenForm(ctx context.Context, userID int64, staff bool) string
}

// StaffProcessor is implemented by plugins that can start something with an ordinary staff message, which
// someone points out with /process. m has that message's content, and the sender and place of /process.
// Return true if the plugin used it.
type StaffProcessor interface {
	ProcessStaff(ctx context.Context, m *models.Message) bool
}

type reprocessing struct{}

// WithReprocessing marks that the message being handled is an old one, which staff run again with /process.
func WithReprocessing(ctx context.Context) context.Context {
	return context.WithValue(ctx, reprocessing{}, true)
}

// Reprocessing reports whether staff asked for this message to be handled. Plugins then don't stay silent
// because the player was asked something similar before.
func Reprocessing(ctx context.Context) bool { return ctx.Value(reprocessing{}) != nil }

// PublicCommand is a command for players, listed in the "/" menu of their private chat with the bot.
// The plugin answers it there in HandlePrivate.
type PublicCommand struct {
	Name        string // without the slash
	Description string
	// InGroups answers the command in other groups the bot is in, and lists it there too.
	// nil for commands that only work in private.
	InGroups func(ctx context.Context, c *Call)
}

// PublicCommander is implemented by plugins that have commands for players.
type PublicCommander interface {
	PublicCommands() []PublicCommand
}

// Chat is a channel or group the bot is in.
type Chat struct {
	ID    int64
	Title string
}

// Style is a button's colour. Options that are equal to each other have none.
type Style string

// The colours mean the same everywhere.
const (
	Green Style = "success" // goes ahead or confirms
	Red   Style = "danger"  // stops, refuses or takes something back
	Blue  Style = "primary" // the main next step
)

// Button is an inline button. Data comes back in Callback.Data when it is pressed
// (at most 50 bytes; the host adds the plugin's name in front).
type Button struct {
	Text   string
	Data   string
	URL    string // opens a link instead; Data is ignored
	Style  Style
	NewRow bool // start a new row of buttons with this one
}

// Picture is a picture that is already on Telegram.
type Picture struct {
	FileID string
	AsFile bool // it was sent as a file, not as a photo
}

// Callback is one press of a plugin's button.
type Callback struct {
	Data           string // the Button's Data
	UserID         int64  // who pressed it
	UserName       string
	ChatID         int64 // where the message with the button is
	MessageID      int
	Private        bool // in the presser's private chat with the bot
	InSupportGroup bool // or in another staff group
	Elsewhere      bool // in another staff group, see Call.Elsewhere
	// All three are false in the game group, where anyone can press it, see Command.GameGroup.
}

// ErrCannotMessage is returned by SendPrivate when the user hasn't started the bot or blocked it.
var ErrCannotMessage = errors.New("the user hasn't started the bot or has blocked it")

// ErrTopicGone is returned by PostPicture and Send when the topic was deleted.
var ErrTopicGone = errors.New("the topic was deleted")

// ErrMessageGone is returned by Pin and Unpin when the message was deleted.
var ErrMessageGone = errors.New("the message was deleted")

// KV is a plugin's private key/value store.
type KV interface {
	Get(ctx context.Context, key string) (value string, ok bool, err error)
	Set(ctx context.Context, key, value string) error
	Delete(ctx context.Context, key string) error
	// List returns every key starting with prefix.
	List(ctx context.Context, prefix string) (map[string]string, error)
}

// Host is what the core bot offers a plugin.
type Host interface {
	// Reply answers a command message (HTML).
	Reply(ctx context.Context, m *models.Message, text string)
	// Post sends a message to the support group, in a topic or in General (threadID 0). HTML.
	Post(ctx context.Context, threadID int, text string, buttons ...Button) error
	// Send sends an HTML message to any chat and returns its ID (for Edit). chatID 0 is the support group.
	// Like SendPrivate, a message to a user's private chat is also shown in their ticket.
	Send(ctx context.Context, chatID int64, threadID int, text string, buttons ...Button) (int, error)
	// Channel finds a channel by @username or ID and checks that the bot may post and edit there.
	// The error is fit to show to staff.
	Channel(ctx context.Context, ref string) (id int64, title string, err error)
	// Channels lists the channels the bot knows it is in. Telegram has no such list, so a channel is only
	// known once the bot was added to it, or a message was posted there, while the bot was running.
	Channels(ctx context.Context) []Chat
	// CreateTopic opens a topic in the support group that isn't anyone's ticket and returns its thread ID.
	// The name can't contain an @username or a user ID, because the bot links such topics to that user.
	CreateTopic(ctx context.Context, name string) (int, error)
	// PostPicture posts a picture in a topic of the support group and returns the message's ID. HTML caption.
	PostPicture(ctx context.Context, threadID int, pic Picture, caption string, buttons ...Button) (int, error)
	// EditCaption replaces the caption (HTML) and buttons of a picture from PostPicture.
	EditCaption(ctx context.Context, messageID int, caption string, buttons ...Button) error
	// ReplacePicture shows another picture in a message from PostPicture.
	ReplacePicture(ctx context.Context, messageID int, pic Picture, caption string, buttons ...Button) error
	// DeletePost removes a message of the bot from the support group. Telegram may refuse it for messages
	// older than 48 hours when the bot isn't allowed to delete messages there.
	DeletePost(ctx context.Context, messageID int) error
	// Pin pins a message in any chat. quiet leaves out the notification to its members.
	Pin(ctx context.Context, chatID int64, messageID int, quiet bool) error
	// Unpin unpins one message.
	Unpin(ctx context.Context, chatID int64, messageID int) error
	// PinnedMessage is the pinned message Telegram shows in a chat, or nil. If several are pinned it's the
	// one that was sent last, no matter when it was pinned.
	PinnedMessage(ctx context.Context, chatID int64) (*models.Message, error)
	// Download fetches a file from Telegram, which allows bots at most 20 MB.
	Download(ctx context.Context, fileID string) ([]byte, error)
	// SendPrivate sends an HTML message to a user's private chat with the bot and returns its ID
	// (for Edit). A copy is shown in the user's ticket, if they have one, so staff can see it.
	SendPrivate(ctx context.Context, userID int64, text string, buttons ...Button) (int, error)
	// ReplyPrivate answers a user's private message (HTML). Like SendPrivate it is shown in their
	// ticket, as a reply to the relayed copy of m when there is one.
	ReplyPrivate(ctx context.Context, m *models.Message, text string, buttons ...Button) (int, error)
	// Edit replaces the text (HTML) and buttons of a message the bot sent. No buttons removes them.
	// chatID 0 is the support group.
	Edit(ctx context.Context, chatID int64, messageID int, text string, buttons ...Button) error
	// SendRich sends a message like Send, or replaces the one with messageID if that isn't 0. lost reports
	// that the text has custom emojis (<tg-emoji>) and Telegram showed ordinary ones instead.
	SendRich(ctx context.Context, chatID int64, threadID, messageID int, text string, buttons ...Button) (id int, lost bool, err error)
	// The rule for every plugin: what a user and the bot say to each other shows in the user's ticket and
	// disturbs staff as little as Telegram allows. The bot's side goes there by itself (Send, SendPrivate,
	// ReplyPrivate, Edit). For the user's side a plugin calls Relay or Show before it answers. The whole chat
	// is one message in the ticket that is edited for every turn, because an edit gives no notification. Its
	// first message is sent without a sound: Telegram has no way to send one without any notification. Only
	// RelayToTeam makes a sound, and always sends a new message.

	// Relay copies a private message the plugin handles into the user's ticket, without a sound.
	// It opens or reopens the ticket if needed.
	Relay(ctx context.Context, m *models.Message)
	// RelayToTeam is Relay with a sound, only for a message someone of the team has to read:
	// the user said it's for them, or the bot tells the user it was passed on.
	RelayToTeam(ctx context.Context, m *models.Message)
	// Show is Relay for a command or an answer in a form. It doesn't open a ticket for someone who has none. Call it before answering.
	Show(ctx context.Context, m *models.Message)
	// IsAdmin reports whether the user may do admin things: everyone in the support group or another
	// staff group can.
	IsAdmin(ctx context.Context, userID int64) bool
	// BotUsername is this bot's @username, without the @.
	BotUsername() string
	// AdminChats are the other staff groups, set with /setadminchat.
	AdminChats() []int64
	// Admins are the people to call in a staff group (0 is the support group): its Telegram admins, and those
	// of the Werewolf group who are in it.
	Admins(ctx context.Context, chatID int64) []models.User
	// ChatID turns what ChatRef returns into a chat's ID. The error is fit to show to staff.
	ChatID(ctx context.Context, ref string) (int64, error)
	// WerewolfGroup is the group set with /setgroup (0 if not set).
	WerewolfGroup() int64
	TicketByThread(ctx context.Context, threadID int) (*Ticket, error)
	TicketByUser(ctx context.Context, userID int64) (*Ticket, error)
	// UserByUsername finds someone who has messaged the bot by @username (without the @), or nil.
	UserByUsername(ctx context.Context, username string) (*Ticket, error)
	// Stats is nil when the stats API isn't configured.
	Stats() Stats
	Data() KV
	Log() *slog.Logger
	Now() time.Time
}
