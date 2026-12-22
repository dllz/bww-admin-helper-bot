# bww-admin-helper-bot

An open-source Telegram bot for running a group's support inbox, with
[Black Werewolf](https://blackwerewolf.com) stats built in.

People DM the bot. Each person gets their own **topic** in your team's private
support group, with a pinned card showing who they are and how they play. Your team
replies in the topic and the bot passes replies back. That's the base for a ticket
system that one group fully controls and can extend.

## Features

**Tickets**
- One forum topic per user, named `Name · ID`. All message types are relayed (text,
  photos, video, voice, files, stickers, polls, locations, …).
- **Pinned player card**: Telegram ID, @username, language, and from the Black Werewolf
  API their games and play time in the last 7 days, whether they're a top player of your
  group last week, total games and win/survival rates.
- Replies are mapped both ways. A reply in the topic shows as a reply in the user's chat,
  and the other way round.
- **Edit sync** both ways: text, captions, and replaced photos, videos, GIFs, audio and files.
- `/delete` as a reply to a message in a ticket deletes it there and in the user's chat. Telegram
  doesn't tell bots when someone deletes a message, so deleting by hand only removes it on one side.
  Bots can only delete messages less than 48 hours old in the user's chat. `/d` and `/del` do the same.
- `/makeprivate` as a reply to a message you sent takes it back from the user's chat but keeps it in
  the ticket as an internal note (same 48-hour limit).
- `/process` as a reply to an older message checks it again as if it was just sent, for messages from before the bot understood them.
  In a ticket, reply to a player's message: a request for a special, a name to book, a GIF choice or a contest picture is picked up
  for that player, who gets the usual answer and buttons in private. The message isn't posted in the ticket again, and the bot says what
  came of it. Outside tickets, reply to a colleague's message about a special to start the form of `/newspecial` with it.
- Everything the bot sends a user by itself (the /start greeting, the auto-reply, stats answers,
  plugin messages) also shows in their ticket, and so do the user's own commands and answers to the bot. A chat with the bot is one
  message in the ticket: every turn is added to it, because an edit gives no notification. Only its first message gives one, without a
  sound (Telegram can't leave that out). A new message starts after a message from staff or for the team, a picture, an hour without
  a turn, a restart of the bot, or when the message is full. Messages for the team are always new messages, with a sound.
  Staff can reply to these messages, which answers the user's newest one in it, or `/delete` them: that removes everything in the
  message from the user's chat, theirs and the bot's.
- Messages starting with `//` are internal notes and never reach the user.
- `/close` closes the ticket and the topic. It reopens when the user writes again. If a
  topic is deleted by hand, a new one is made on the next message.
- If the user blocked the bot, the topic says the reply wasn't delivered.
- **Spam check** (needs the stats API): someone who never played a Black Werewolf game gets a small sum with
  answer buttons before their messages reach staff. Their messages (up to 20) are held and delivered once they
  answer. They're asked only once; three wrong answers lock them out for an hour. Players with games never see
  it, and if the API is down new people are let through.
- Everyone in the support group is staff and can use every command and button. They don't need to be a Telegram
  admin there, so only add people you trust.
- **Commands in another staff group**: pick it with `/setadminchat`. Commands, their buttons and `/newspecial` work there,
  and everyone in it counts as staff, so only private groups can be picked. Tickets, requests and reports still go to the support group only. Commands about a ticket's topic
  need the support group. Make the bot an admin there, or it can't read answers to its questions or check who presses a button.

**Taking over from Livegram (or another bot)**

Run this bot with the same bot token and point it at the same group. Existing topics
(Livegram names them `Name | @username`) are taken over as they come up:
- When someone posts in an old topic, the bot learns the topic's name.
- When a user writes to the bot, a learned topic with their @username or ID in the name is
  reused instead of creating a new one. Their card is pinned there.
- Replying to one of the user's forwarded messages in an old topic links it to that user
  and delivers the reply. This works unless the user hides their account on forwards.
- `/link` in a topic links it by hand: `/link <user id>`, or plain `/link` to use the
  topic's @username (once that user has written to the bot) or the forwarded message you're replying to.

- **Startup scan:** the Bot API can't list topics, so on first start the bot looks for old topics
  in the background. It checks message IDs from newest to oldest and posts a short "now handled by
  the bot" note in each old ticket topic, which tells it the topic's name. Notes in topics that
  aren't tickets are deleted again. Progress is saved and reported in General, and `/scan` runs it
  again. After the scan, a user's first message goes straight to their old topic.

Livegram's bans are not imported.

**Plugins** (optional, enable with `PLUGINS=name,other`, or `PLUGINS=all` for every plugin, also ones added in later versions)

Group-specific features live in plugins under `internal/plugins/`, kept out of the core. Each
plugin gets its own staff commands, background work and private key/value storage through
the small interface in `internal/plugin`.

- `checkgames`: weekly games checks, for example for someone unbanned on condition they
  play 45 games a week.
  - `/checkgames [user id] [games] [weeks]`: in a ticket topic the user is the ticket's user. Games
    default to `/setcheckgames` (45), weeks to 1. The bot records the player's total games, and every
    7 days it reports how many they played that week against the target, in their ticket topic
    (or General). If the stats API is down at report time, the report waits until it's back.
  - `/stopcheckgames [user id]` stops a check (in a ticket topic the ID is optional; `/cancelcheck` does the same).
  - `/lastgames [user id] [days]`: how many games a player finished in the group set with `/setgroup` in the last
    7 days, or any number of days up to 90. In a ticket topic the ID is optional, so `/lastgames 14` is that user's last
    14 days. In General without an ID it shows everyone being checked. Long periods can take a few minutes,
    because the bot reads the group's games 25 at a time and stays under the API's rate limit.
  - `/checks` lists running checks, and `/setcheckgames <n>` sets the default.
  - The weekly reports count games across all groups, since the API gives a per-player total. `/lastgames` counts
    only your group, so the two can differ.
- `topgifs`: each week's top 3 players may choose a personal GIF.
  - Every week (Monday 00:00 UTC by default; `/settopgifs <day> <hour>`), the bot takes the top 3
    of the group set with `/setgroup` and DMs each one who has started the bot, explaining the
    `<Purpose> <GifHash>` format (hash from @blackwerewolfgifs, purposes from the Werewolf bot's `/addgif`
    help). Nothing happens until `/setgroup` is set; the log says so.
  - While a top player's GIF is unclaimed, a GIF they send goes to their ticket as usual and the bot
    replies to it: it assumes it's for their top-player GIF and explains the format. A
    **🙈 Not for my top-player GIF, ignore** button lets them say otherwise; that lasts until they're
    a top player again.
  - They can also send the purpose and hash one by one, in any order, or with brackets, an `ID:` line or `/addgif` around them.
    The bot asks for what's missing and shows what it understood, and after two failed tries offers to ask the team.
  - When they send `<Purpose> <GifHash>`, their ticket gets a ready `/addgif <Purpose> <GifHash> <UserID>`
    with a **✅ Mark done** button. Pressing it shows who did it and tells the player.
    After that their messages are ordinary ones again.
  - Players who haven't started the bot are listed, so admins can nudge them. `/topgifsnow` in a player's
    ticket (or `/topgifsnow <user id>`) then invites just that player; in General it reruns the whole top 3.
  - Top players can give their GIF to someone else. When a player who isn't invited sends the bot a GIF
    while a top player's GIF is still open, it goes to their ticket as usual and the admins are asked
    there (once a week per player) who gave it to them: a **🎁 #n Name** button per top player, or
    **✖️ No**. `/transfergif` in the new player's ticket shows the same buttons;
    `/transfergif <from id>` (in their ticket) or `/transfergif <from id> <to id>` does it directly.
    A transfer edits the giver's invitation (and the bot's reply to their GIF) to say it went to
    someone else, and invites the new player, who then goes through the same GIF steps.
  - Top players can also do it themselves, no admin needed: the invitation has a
    **🎁 Give my GIF to someone else** button. They then send the player's `@username` or Telegram ID,
    confirm, and the bot does the transfer and posts a note in their ticket. Usernames are found among
    people who have messaged the bot and on the group's top list; IDs are checked against the stats API.
    A GIF someone was given can't be passed on.
  - `/givegif` in anyone's ticket (or `/givegif <user id or @username>`) starts the same GIF steps for them,
    top player or not. It doesn't use up a top player's GIF, and a new weekly round doesn't cancel
    one that's less than a week old.
  - A top player who couldn't be invited gets their invitation as soon as they message the bot.
  - `/topgifs` shows this week's top players and their choices. Other DMs still go to the player's ticket.
  - After an update the bot doesn't invite anyone straight away; the first round is the next scheduled one.

- `piccontest`: a picture contest with an AI check and ratings.
  - `/startcontest <title>` opens a contest and a new topic for it. `/startcontest 7d <title>` also closes it
    after 7 days, and `/startcontest #3 <title>` when special 3 starts (with the `events` plugin; `/specials` shows the
    numbers). If that special is moved, the contest's end moves too. The bot answers with a text you can post for the players.
  - `/contestends 4d`, `/contestends #3` or `/contestends off` changes the end of the running contest.
  - While a contest is open and a player sends the bot a picture, it asks whether to enter it. **✅ Enter it** puts it in the
    contest. **✖️ No, it's for the team** sends it to their ticket as usual, and so does not answering for 10 minutes.
    Each player can have one picture in; they can withdraw it and enter another, up to 3 per contest. `/contest` tells them about the contest.
  - Entered pictures are checked for signs of AI and posted in the contest's topic with the result and buttons from 1 to 5.
    Everyone in the support group can rate each picture once, change it, or take it back by pressing the same number.
    If a check failed, a button repeats it. Sightengine is skipped when another check already says a picture is likely AI.
  - **🚫 Eliminate** under a picture takes it out of the contest and removes it from the topic at once, so the topic only has valid
    pictures. The player isn't told, unless they try to withdraw it, and it counts for their 3 pictures. `/contestentries out`
    lists the eliminated ones, to put them back with their ratings.
  - `/contestentries` goes through the valid pictures one by one, to rate or eliminate them, also after the contest is closed.
    To remove posts older than 48 hours the bot must be allowed to delete messages; otherwise they're marked as eliminated.
  - `/checkalerts` sends you a private message when Sightengine's free checks for the day or month are used up, so you can decide
    to wait or pay. The contest goes on either way. `/checkalerts off` stops it.
  - `/contestresults` shows the ranking. `/stopcontest` closes the contest and posts the ranking in its topic.
  - The AI checks. Each is optional, and pictures are only sent to the companies you set up (players are told which):

    | Check | Finds | Needs |
    | --- | --- | --- |
    | OpenAI | Pictures made with OpenAI's own tools (Content Credentials, SynthID watermark) | `OPENAI_API_KEY` |
    | Google Verify AI | How likely it is AI-made by any model, and Content Credentials | `GOOGLE_APPLICATION_CREDENTIALS`, and [access from Google](https://docs.cloud.google.com/gemini/platform/models/safety/verify-ai) |
    | [Sightengine](https://sightengine.com) | How likely it is AI-made by any model, from the pixels, so also for photos | `SIGHTENGINE_API_USER` and `SIGHTENGINE_API_SECRET`. The free plan has 2,000 operations a month, at most 500 a day, and a picture takes 5 |
    | File | AI labels in the file, from Adobe, Midjourney, Stable Diffusion and others; not verified | nothing |

  - A picture with no signs of AI can still be AI-made, and a check can be wrong. The bot only shows what it found; it
    never rejects an entry. Telegram strips labels from pictures sent as a photo, so sending them as a file gives a better check.

- `events`: specials (event games), from request to announcement, with name booking.
  - Players request one with `/special` (or `/event`). When a message looks like a request, the bot offers the form;
    the message still goes to their ticket. Staff use `/newspecial` in General. The bot asks for the title, date, time and zone,
    mode, language, disabled roles, where, side notes and names, and shows a preview before sending.
  - Every request, also from staff, is posted in the specials topic and needs **✅ Approve** there. **📝 Add text** puts your
    own text above the channel post. `/editspecial <number> <field> <value>` changes a special, also after it's posted.
    The post keeps the emojis of the request; `/editspecial <number> emojis` with a message pasted below it takes over those of that message.
    Bots can't use Premium emojis in a channel, so if there were any, staff get the post with them to paste over the channel post.
    That needs Telegram Premium on the account that owns the bot, and for whoever pastes it.
  - An approved special is posted in the channel 7 days before it starts, or straight away if it's sooner. The post shows the time in
    the reader's own time zone with a countdown, and is updated when the special is changed or cancelled.
  - Whenever the coming specials change, the bot posts a ready `/extra #special` text with all of them in the specials topic. Copy it to
    your group: bots can't use each other's commands. `/specialtext` shows it again.
  - Names: a special can have a pattern (`Krissy's ...`), a theme (`any movie villain`) or a list of names to choose from. If the names are vague and the side notes mention names too, Groq compares them and the preview warns if they don't match. From 7 days
    before until the start, players book one name each with `/names`, `/specials` or the button on the channel post. An ordinary message like "I book Robin" works too, if the name is on the list. Names too close to
    a taken one are refused. `/specialnames <number>` shows who booked what, and `/removename <number> <name>` frees one.
  - `/booked` in the game group posts who booked which name, for when the game starts. It takes the special that is starting, or the
    next one. If the special has a list of names, it also shows which are still free, and so does `/specialnames`. Anyone in the group can use it, and it doesn't ping the players.
  - Reminders: 30 minutes before a special the bot tags the admins in the admin chats (or in General if there are none), and 25 minutes
    before it posts a reminder for the players in the game group (`/setgroup`) and pins it until the start. It tags the Telegram admins of the
    admin chat, and those of the game group who are in the admin chat. If the special is moved or cancelled, the reminder says so and is unpinned.
  - `/specials` lists what's coming, for players in private and in groups. In the support group it also shows open requests and has
    buttons to cancel a special.
  - Setup: make the bot an admin of the channel with the right to post and edit messages, then pick it with `/setspecials` and run
    `/setspecials group @yourgroup` (suggested for "Where"). `/setspecials here` picks the topic; otherwise the bot makes one.
  - With a self-hosted Bot API server that is too old for Telegram's date format, posts show the time in UTC instead.

- `pinner`: keeps a message pinned in the game group or an admin chat, also when something else is pinned.
  - `/autopin 2h` as a reply to a message pins it that long: `30m`, `2h`, `3d`, `1w`, `#3` (until special 3 starts, also if it's moved),
    `contest` or the contest's name (until the picture contest ends) or `forever`. Without a time you pick from buttons. Only the team can use it, players get no answer.
  - From the support group or an admin chat, `/autopin <link of a message> 2h` does the same for a message elsewhere.
  - When something else is pinned over it, that gets its turn and then the earlier message is back. The game's list of players stays until
    joining ends; any other message until the running game ends, or for an hour if there's no game. Pins from before yours come back after it.
  - If a bot's message is pinned over yours and the stats show no game, the bot can't tell whether it's a list of players. After about
    90 seconds it asks in the game group how long it should stay. Only the team can use the buttons. Without an answer that's an hour at most.
  - `/autopin` shows what's pinned, with buttons to stop. `/autopin off` stops the newest, or the one you reply to. Unpinning by hand
    doesn't: the bot puts it back.
  - Without a pin of the team, the bot leaves other pins alone.
  - The bot must be an admin with the right to pin messages. It looks for new pins every 20 seconds, because Telegram doesn't tell bots
    what other bots do. Seeing whether a game is running needs the stats API; without it, everything else is pinned for an hour.

**Free text in forms** (optional, `GROQ_API_KEY`)

The forms of `events` and `topgifs` accept messy input: several answers in one message, brackets, labels, typos. With a
[Groq](https://console.groq.com/keys) API key they also understand plain sentences, like "krissy's 2k special next tuesday noon
gmt, chaos, no thief". Only text typed into an open form is sent to Groq, without names or IDs, and only when the built-in rules
can't explain all of it. Every value is checked by the bot and confirmed by the player. Messages are read one at a time,
within Groq's limits (the free plan allows 100 requests a day and 10 a minute; a higher plan's limits are picked up by itself). A message
waits up to 75 seconds for its turn. If that isn't enough, or Groq is down or the day's requests are used up, the
bot asks for each field instead. `GROQ_MODEL` changes the model (default `openai/gpt-oss-120b`; it must support strict JSON schemas).

**Finding commands**
- `/find <words>` (or `/help <words>`) searches the staff commands by name, description and related words, so
  `/find cancel` finds `/stopcheckgames`. Small typos are fine.
- A mistyped command gets a "Did you mean …?" with the right one to copy, for staff and in players' private chats.
- Inline search: type `@yourbot stop` in the support group and matches appear as you type. Picking one runs it, or,
  for commands that need more input or shouldn't run by accident (like `/ban`), posts what it does. Those posts are
  never sent to the ticket's user. Only members of the support group get results.
  To turn it on, send `/setinline` to [@BotFather](https://t.me/BotFather), then restart the bot.
- `/help` lists everything.

**Settings** (anyone in the support group, stored in the database)
- After an update with something new, the bot posts a short list in the admin chats, or in General if there are none. The list is in
  `internal/app/changes.go`.
- Chats are picked from buttons. Telegram has no list of the chats a bot is in, so the bot offers the ones it was added to or saw a
  message in while running. A link to any message in the chat works too; invite links don't, bots can't look those up.
- `/setadminchat`: another staff group where commands work.
- `/setgroup`: your Werewolf group, used for "top player last week" on the card and for stats in the support group.
- `/setgreeting <text>`: the reply to /start. `/setautoreply <text>`: sent once when a new ticket opens (`off` to disable).
- `/settings`: show everything.

**Bans**
- `/ban [reason]` and `/unban` inside a ticket topic.
- `/ban <id> [reason]` and `/unban <id>` anywhere in the support group, General
  included. These work for people who have never messaged the bot.
- `/banned` lists bans. Banned users' messages and edits are silently dropped.

**Stats** (in any group the bot is in)

| Command | Shows |
| --- | --- |
| `/stats` | Your stats, or someone's if you reply to them, or `/stats <id>`. In a ticket topic it shows the ticket owner's stats. |
| `/groupstats` | Games played in the group and the top players |
| `/topplayers` | Top 10 players by games in the last 7 days |
| `/live` | The game running right now and who's alive |

The API takes an `X-API-Key` header. To try the client against your own API and group:
`BWW_LIVE_API_URL=<api url> BWW_LIVE_GROUP=<group id> BWW_LIVE_PLAYER=<user id> go test -run Live -v ./internal/format`

In the support group and in private chats these report on the Werewolf group set with `/setgroup`.

**If the stats API is down, nothing breaks.** Messages are relayed first, and stats are
fetched afterwards with a short timeout. The card then shows just the ID and
"stats unavailable" (use `/refresh` later), and stats commands say so. After repeated
failures the bot stops calling the API for a minute.

## Setup

1. Create a bot with [@BotFather](https://t.me/BotFather) and copy the token.
2. Create a private supergroup for your team and turn on **Topics**.
3. Add the bot as an admin with **Manage topics** and **Pin messages**.
4. Find the group's ID (it starts with `-100`). For example, forward a message from the
   group to [@RawDataBot](https://t.me/RawDataBot).
5. Copy [`.env.example`](.env.example) to `.env` and fill in `BOT_TOKEN` and
   `SUPPORT_CHAT_ID`, plus `BWW_API_URL` and `BWW_API_HEADERS` if you want stats.
6. Start the bot, then in the support group's General topic:
   - `/setgroup <your Werewolf group id>`
   - optionally `/setgreeting <text>` and `/setautoreply <text>`
   - `/settings` shows the current values.

At startup the bot checks that the support group has Topics on and that the bot has the
rights it needs. If not, it exits and says what's missing.

### Docker

Images are on Docker Hub as [`stubbornrobot/bww-admin-helper-bot`](https://hub.docker.com/r/stubbornrobot/bww-admin-helper-bot) (linux/amd64).
`latest` follows `main`, and version tags such as `v1.2.3` publish `1.2.3`.

```sh
docker run -d --name bww-admin-helper-bot --restart unless-stopped \
  --env-file .env -v bww-admin-helper-bot:/data stubbornrobot/bww-admin-helper-bot:latest
```

To build it yourself: `docker build -t bww-admin-helper-bot .`

The image is about 15 MB and has no shell (distroless, runs as non-root). Everything
the bot remembers lives in one SQLite file, `/data/bot.db`. Keep the volume and back up
that file. The container runs as uid 65532, so a host folder mounted at `/data` must be
writable by it (`chown 65532:65532 <folder>`), or run it with `--user` set to the folder's owner.

If the bot token was used by Livegram or another webhook-based service, disconnect it there
first. At startup the bot removes any leftover webhook and keeps the pending messages.

Building on an Apple Silicon Mac for an x86 server: `docker buildx build --platform linux/amd64 -t … .`

### Without Docker

Go 1.26+:

```sh
go build -o bww-admin-helper-bot ./cmd/bww-admin-helper-bot
set -a; . ./.env; set +a; ./bww-admin-helper-bot
```

## Development

```sh
go test -race ./...
```

| Package | What |
| --- | --- |
| `cmd/bww-admin-helper-bot` | startup, checks, wiring |
| `internal/app` | update routing, ticket relay, staff commands, stats commands, topic takeover |
| `internal/store` | SQLite: tickets, bans, message links, migrations |
| `internal/bww` | Black Werewolf API client (cache, timeouts, circuit breaker) |
| `internal/extract` | reads form fields from free text (Groq) |
| `internal/forms` | helpers for reading messy form input |
| `internal/aicheck` | AI checks for pictures (OpenAI, Google, labels in the file) |
| `internal/format` | HTML messages |
| `internal/config` | environment settings |
| `internal/plugin` | the plugin interface |
| `internal/plugins/*` | optional plugins (e.g. `checkgames`) |

The app talks to Telegram through a small `Telegram` interface, so the relay is tested
against a fake. See `internal/app/app_test.go`.

## License

[GNU AGPL v3](LICENSE). You can use, change and host this freely. If you run a
modified version, you have to share its source with its users under the same license.
