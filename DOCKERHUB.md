# bww-admin-helper-bot

**A self-hosted Telegram support inbox for your group: one forum topic per user, with [Black Werewolf](https://blackwerewolf.com) stats built in.**

People DM your bot. Each person gets their own topic in your team's private support group, with a pinned card showing who they are. Your team replies in the topic and the bot passes the reply back. It's a free, open-source alternative to Livegram-style feedback bots, and it can take over the topics such a bot already created.

Source, issues and docs: **https://github.com/dllz/bww-admin-helper-bot**

---

## Features

- 🎫 **One topic per user** in a forum supergroup. Relays text, photos, video, voice, files, stickers, polls and locations.
- 🪪 **Pinned player card** in every topic, showing the Telegram ID and @username. With stats on, it also shows games played in the last 7 days, whether the user was a top player in your group last week, and their totals.
- 🔁 **Two-way replies and edit sync.** Replies show as replies on both sides, and edits are mirrored.
- 📝 **Internal notes.** Staff messages starting with `//` never reach the user.
- 🚫 **Bans.** `/ban` and `/unban` work in a topic, and `/ban <id>` and `/unban <id>` work from General, even for people who never wrote to the bot.
- 🤖 **Spam check.** With stats on, people who never played a game answer a small sum before their messages reach staff.
- ✅ **Tickets.** `/close` closes a ticket, and it reopens automatically when the user writes again. A deleted topic is recreated.
- 🔄 **Takeover.** It can take over existing Livegram topics (`Name | @username`) as they come up, or with `/link`.
- 🐺 **Black Werewolf stats.** `/stats`, `/groupstats`, `/topplayers` and `/live` work in any group the bot is in.
- 🛡️ **Survives API outages.** If the stats API is down, messages are still relayed and stats commands just say so.
- ⚙️ **Settings from Telegram.** Staff run `/setgroup`, `/setgreeting`, `/setautoreply` and `/settings`.
- 🪶 **Small and simple.** One static Go binary, about 6 MB compressed, distroless, runs as non-root. The data lives in a single SQLite file.

## Quick start

1. Create a bot with [@BotFather](https://t.me/BotFather).
2. Create a private supergroup for your team and turn on **Topics**.
3. Add the bot as an admin with **Manage topics** and **Pin messages**.
4. Run it:

```sh
docker run -d --name bww-admin-helper-bot --restart unless-stopped \
  -e BOT_TOKEN=123456:ABC... \
  -e SUPPORT_CHAT_ID=-100xxxxxxxxxx \
  -v bww-admin-helper-bot:/data \
  stubbornrobot/bww-admin-helper-bot:latest
```

5. In the support group's General topic, run `/settings`. If you use stats, also run `/setgroup <your Werewolf group id>`.

At startup the bot checks the group and its own rights. If something is wrong, it exits with a message saying what to fix.

### docker compose

```yaml
services:
  bot:
    image: stubbornrobot/bww-admin-helper-bot:latest
    restart: unless-stopped
    environment:
      BOT_TOKEN: "123456:ABC..."
      SUPPORT_CHAT_ID: "-100xxxxxxxxxx"
      # Optional: Black Werewolf stats
      # BWW_API_URL: "https://your-bww-api"
      # BWW_API_HEADERS: "X-API-Key=your-key"
    volumes:
      - bot-data:/data
volumes:
  bot-data:
```

## Environment variables

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `BOT_TOKEN` | ✅ | | Bot token from @BotFather |
| `SUPPORT_CHAT_ID` | ✅ | | ID of the forum supergroup that holds the tickets (`-100…`) |
| `BWW_API_URL` | | *(stats off)* | Base URL of the Black Werewolf stats API |
| `BWW_API_HEADERS` | | | Auth headers as `Name=value,Other=value`, e.g. `X-API-Key=mykey` |
| `STATS_CACHE_SECONDS` | | `60` | How long API answers are cached (`/live` is capped at 30 s) |
| `BWW_API_TIMEOUT_SECONDS` | | `5` | Timeout per API request |
| `NOTE_PREFIX` | | `//` | Staff messages starting with this stay internal |
| `DB_PATH` | | `/data/bot.db` | SQLite database file |
| `TELEGRAM_API_URL` | | | A self-hosted Bot API server, if you run one |
| `LOG_LEVEL` | | `INFO` | `DEBUG`, `INFO`, `WARN` or `ERROR` |
| `PLUGINS` | | | Optional modules, comma-separated, or `all` for every one, also those added in later versions. `checkgames` adds weekly games checks (`/checkgames`, `/stopcheckgames`, `/lastgames`, `/checks`, `/setcheckgames`). `topgifs` lets each week's top 3 players choose a personal GIF and gives admins a ready `/addgif` command (`/topgifs`, `/topgifsnow`, `/settopgifs`, `/settopgifhere`, `/transfergif`, `/givegif`); top players can give their GIF to someone else. `piccontest` runs picture contests with an AI check and ratings (`/startcontest`, `/contestends`, `/stopcontest`, `/contestresults`). `events` handles specials: requests, approval, channel posts, an `/extra #special` text and name booking (`/newspecial`, `/specials`, `/editspecial`, `/specialtext`, `/specialnames`, `/removename`, `/setspecials`), and reminds admins and players before one starts. `pinner` keeps a message pinned for a set time, also when something else is pinned (`/autopin`) |
| `GROQ_API_KEY` | | | `events`, `topgifs`: understand plain sentences in forms, using Groq |
| `GROQ_MODEL` | | `openai/gpt-oss-120b` | Groq model; it must support strict JSON schemas |
| `OPENAI_API_KEY` | | | `piccontest`: check pictures for OpenAI's marks |
| `GOOGLE_APPLICATION_CREDENTIALS` | | | `piccontest`: path in the container of a Google service account key (JSON) with access to Verify AI |
| `GOOGLE_CLOUD_PROJECT` | | | `piccontest`: only if it isn't the key's own project |
| `SIGHTENGINE_API_USER`, `SIGHTENGINE_API_SECRET` | | | `piccontest`: ask Sightengine how likely a picture is AI-made |

The greeting, the new-ticket auto-reply and your Werewolf group are **not** environment variables. Staff set them in Telegram, and they're stored in the database.

## Volumes and permissions

| Path | Contents |
| --- | --- |
| `/data` | `bot.db`: tickets, topic links, bans, settings. Back this file up. |

The container runs as **uid 65532**. If you bind-mount a host folder, make it writable for that user:

```sh
chown -R 65532:65532 /path/to/appdata/bww-admin-helper-bot
```

You can also start the container with `--user` set to the folder's owner. On unRAID that's `--user 99:100` in Extra Parameters.

## Tags

| Tag | |
| --- | --- |
| `latest` | The newest build of `main` |
| `x.y.z`, `x.y` | Releases |
| `sha-xxxxxxx` | A specific commit |

Images are built for **linux/amd64**.

## Commands

**Ticket topics (staff):** `/close`, `/ban [reason]`, `/unban`, `/refresh` (reload the player card), `/info`, `/stats`, `/link [user id]`

**Anywhere in the support group (staff):** `/ping`, `/ban <id> [reason]`, `/unban <id>`, `/banned`, `/tickets`, `/help`, `/find <words>` (or `@yourbot <words>` after turning on `/setinline` in @BotFather) to search the commands

**Settings (staff):** `/scan`, `/settings`, `/setgroup <id>`, `/setgreeting <text>`, `/setautoreply <text|off>`

**Stats (everyone, any group):** `/stats` (or reply to someone, or `/stats <id>`), `/groupstats`, `/topplayers`, `/live`

## Switching from Livegram

Revoke the bot's token in @BotFather (or disconnect the bot in Livegram), then put the new token in this container. The bot removes the old webhook at startup and keeps any pending messages. On first start the bot scans for the old topics in the background and posts a short note in each old ticket topic. After that, users' messages go straight to their old topics. Livegram's bans aren't imported.

## License

[AGPL-3.0](https://github.com/dllz/bww-admin-helper-bot/blob/main/LICENSE). Free to use, change and host. If you run a modified version, you must share its source under the same license.
