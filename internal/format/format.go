// Package format builds the bot's HTML messages. Every value from users or the API is escaped.
package format

import (
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	"github.com/dllz/bww-admin-helper-bot/internal/bww"
)

var esc = html.EscapeString

var medals = []string{"🥇", "🥈", "🥉"}

// Mention links a user by ID.
func Mention(userID int64, name string) string {
	if name == "" {
		name = strconv.FormatInt(userID, 10)
	}
	return fmt.Sprintf(`<a href="tg://user?id=%d">%s</a>`, userID, esc(name))
}

func pct(part, whole int) string {
	if whole == 0 {
		return "–"
	}
	return fmt.Sprintf("%.0f%%", float64(part)/float64(whole)*100)
}

func duration(minutes int) string {
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
}

func num(n int) string {
	s := strconv.Itoa(n)
	if n < 0 {
		return s
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// CardUser is who a ticket belongs to.
type CardUser struct {
	ID       int64
	Name     string
	Username string
	Language string
}

// CardStats is the stats part of the card.
type CardStats struct {
	Enabled bool         // stats configured at all
	Loading bool         // first render, before the API has answered
	Summary *bww.Summary // nil with Err set = the API failed
	Err     error
}

var languageNames = display.English.Languages()

// LanguageName turns a language code like "ru" or "pt-br" into "Russian (ru)".
// Anything it can't read, such as a name the API already spelled out, comes back unchanged.
func LanguageName(code string) string {
	tag, err := language.Parse(code)
	if err != nil {
		return code
	}
	name := languageNames.Name(tag)
	if name == "" {
		return code
	}
	return name + " (" + code + ")"
}

// Card is the pinned message at the top of every ticket topic.
func Card(u CardUser, s CardStats, notePrefix string, at time.Time) string {
	var b strings.Builder
	b.WriteString("🎫 <b>Ticket</b>\n")
	fmt.Fprintf(&b, "👤 %s\n", Mention(u.ID, u.Name))
	fmt.Fprintf(&b, "🆔 <code>%d</code>\n", u.ID)
	if u.Username != "" {
		fmt.Fprintf(&b, "🔗 @%s\n", esc(u.Username))
	}
	if u.Language != "" {
		fmt.Fprintf(&b, "🌐 %s\n", esc(LanguageName(u.Language)))
	}
	if s.Enabled {
		b.WriteString("\n🐺 <b>Black Werewolf</b>\n")
		switch {
		case s.Loading:
			b.WriteString("⏳ Loading stats…\n")
		case s.Summary == nil:
			b.WriteString("⚠️ Stats unavailable right now. Use /refresh later.\n")
		case s.Summary.Stats == nil:
			b.WriteString("No games played yet.\n")
		default:
			writeCardStats(&b, s.Summary)
		}
		fmt.Fprintf(&b, "<i>Updated %s UTC</i>\n", at.UTC().Format("2006-01-02 15:04"))
	}
	fmt.Fprintf(&b, "\nReply here to answer. Messages starting with <code>%s</code> stay internal.\n", esc(notePrefix))
	b.WriteString("/close · /ban [reason] · /unban · /refresh · /info")
	return b.String()
}

func writeCardStats(b *strings.Builder, sum *bww.Summary) {
	st := sum.Stats
	if a := st.PreviousActivity; a != nil && a.Games > 0 {
		fmt.Fprintf(b, "📅 Last 7 days: <b>%s games</b> (%s)\n", num(a.Games), duration(a.Minutes))
	} else {
		b.WriteString("📅 Last 7 days: no games\n")
	}
	switch {
	case !sum.TopKnown:
		// no group configured or lookup failed: say nothing rather than guess
	case sum.TopRank > 0:
		fmt.Fprintf(b, "🏆 Top player last week: <b>#%d</b> (%s games)\n", sum.TopRank, num(sum.TopGames))
	default:
		b.WriteString("🏆 Not in last week's top 10\n")
	}
	fmt.Fprintf(b, "🎲 Total: %s games · won %s · survived %s\n",
		num(st.GamesPlayed), pct(st.GamesWon, st.GamesPlayed), pct(st.GamesSurvived, st.GamesPlayed))
	if st.MostCommonRole != "" {
		fmt.Fprintf(b, "🎭 Most common role: %s\n", esc(st.MostCommonRole))
	}
}

// PlayerStats is the /stats reply.
func PlayerStats(name string, st *bww.PlayerStats) string {
	var b strings.Builder
	fmt.Fprintf(&b, "🐺 <b>%s</b>\n", esc(name))
	if st.Rank != "" {
		fmt.Fprintf(&b, "🎖 Rank: %s\n", esc(string(st.Rank)))
	}
	fmt.Fprintf(&b, "🎲 Games: <b>%s</b>\n", num(st.GamesPlayed))
	fmt.Fprintf(&b, "🏅 Won: %s (%s)\n", num(st.GamesWon), pct(st.GamesWon, st.GamesPlayed))
	fmt.Fprintf(&b, "💀 Lost: %s (%s)\n", num(st.GamesLost), pct(st.GamesLost, st.GamesPlayed))
	fmt.Fprintf(&b, "🛡 Survived: %s (%s)\n", num(st.GamesSurvived), pct(st.GamesSurvived, st.GamesPlayed))
	if st.MostCommonRole != "" {
		fmt.Fprintf(&b, "🎭 Most common role: %s\n", esc(st.MostCommonRole))
	}
	if st.MostKilled != nil {
		fmt.Fprintf(&b, "🔪 Killed most: %s\n", esc(st.MostKilled.Name))
	}
	if st.MostKilledBy != nil {
		fmt.Fprintf(&b, "⚰️ Killed most by: %s\n", esc(st.MostKilledBy.Name))
	}
	if a := st.PreviousActivity; a != nil {
		fmt.Fprintf(&b, "📅 Last 7 days: %s games (%s)\n", num(a.Games), duration(a.Minutes))
	}
	return strings.TrimRight(b.String(), "\n")
}

// TopPlayers lists a group's weekly top players.
func TopPlayers(g *bww.Group) string {
	top := g.SortedTop()
	if len(top) == 0 {
		return "No games in the last 7 days."
	}
	lines := []string{"🏆 <b>Top players (last 7 days)</b>"}
	for i, p := range top {
		badge := strconv.Itoa(i+1) + "."
		if i < len(medals) {
			badge = medals[i]
		}
		lines = append(lines, fmt.Sprintf("%s %s — %s games", badge, esc(p.Player.Name), num(p.Games)))
	}
	return strings.Join(lines, "\n")
}

// GroupStats is the /groupstats reply. games < 0 means unknown.
func GroupStats(g *bww.Group, games int64) string {
	name := g.Name
	if name == "" {
		name = "This group"
	}
	lines := []string{"📊 <b>" + esc(name) + "</b>"}
	if games >= 0 {
		lines = append(lines, "🎲 Games played: <b>"+num(int(games))+"</b>")
	}
	if g.Language != "" {
		lines = append(lines, "🌐 Language: "+esc(LanguageName(g.Language)))
	}
	return strings.Join(lines, "\n") + "\n\n" + TopPlayers(g)
}

// LiveGame is the /live reply.
func LiveGame(g *bww.LiveGame) string {
	if g == nil {
		return "No game is running right now."
	}
	alive := 0
	for _, p := range g.Players {
		if p.IsAlive {
			alive++
		}
	}
	head := "🎮 <b>Game in progress</b>"
	if g.GamePhase != "" {
		head += " — " + esc(g.GamePhase)
	}
	if g.Day > 0 {
		head += fmt.Sprintf(", day %d", g.Day)
	}
	lines := []string{head, fmt.Sprintf("👥 %d/%d alive", alive, len(g.Players))}
	for _, p := range g.Players {
		icon := "💀"
		if p.IsAlive {
			icon = "🙂"
		}
		lines = append(lines, icon+" "+esc(p.Name))
	}
	return strings.Join(lines, "\n")
}
