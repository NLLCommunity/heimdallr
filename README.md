# Heimdallr

Heimdallr is a light bot for doing moderation tasks. It has been developed for the Norwegian Language Learning Discord server, but can be used on any server.

It is developed in Go, and uses the Disgo library for Discord.

## Gatekeep approval

Moderators with **Kick Members** can use `/approve user:<member>` or the
**Approve** user context action. A recorded review uses the roles captured when the review began, even after
switching systems. For
members awaiting review from before the upgrade, Gatekeep identifies the
system by the member's pending role. If both systems match, use the `system`
option on `/approve` to choose the intended configuration.

If the approved role cannot be added, the pending role stays in place. If
adding approval succeeds but removing the pending role fails, retry approval
to finish clearing the pending role. Manual Gatekeep can send an optional welcome message after the role changes
complete. A missing channel or failed welcome leaves the approval in place.

Gatekeep's global enable setting controls join automation. Manual Gatekeep
can assign its pending role on join. Conditional Gatekeep with no enabled
rules holds every new member for review. Conditional approval needs distinct
pending and approved roles that the bot can manage. Missing roles, Discord
permission failures, and unavailable rule inputs are recorded or logged for
moderator follow-up.

Set **Pending member message** under **Settings → Gatekeep → Conditional** to
tell members what to do while they wait for review. Choose a text channel
pending members can read and enter a plain-text template. Conditional Gatekeep
sends it once after applying the pending role. Leave the message blank to
disable it. Approval under Conditional Gatekeep only changes roles.

Conditional review reasons go to the configured moderator channel and appear
in the approval response. A missing channel or failed notification leaves the
review pending. Gatekeep records a send attempt before contacting Discord and
avoids resending it on duplicate events, including after an interrupted send
whose delivery is uncertain. Existing reviews keep their originating settings
through policy edits, system switches, and restarts.

`/prune-pending-members` lists members who still hold the pending role for
that review and meet the joined-for-days cutoff. Confirmation checks their
current membership and roles again. Members who have been approved, have
rejoined, or whose membership cannot be verified are skipped. A confirmed
prune or departure clears the current membership's review record.

Rules use names such as `account_age`, `names`, and `server_tag` directly.
For example, `account_age < duration("30d")` holds accounts under 30 days
old. Durations accept days (`d`), weeks (`w`), and Go's shorter units. A day
is 24 hours and a week is seven days. You can combine units as in
`duration("1w2d12h")`. The dashboard lists the available inputs, rule
syntax, and functions with examples.

### Roll out or roll back Gatekeep

On upgrade, the database keeps the existing manual settings and resolves an
empty selector to Manual. To start conditional admission, configure both
roles, save and preview the rules, then choose Conditional and enable
Gatekeep globally. Switching to Manual affects new joins. Recorded reviews
keep their original system and roles.

Before deploying a previous binary, disable Gatekeep globally and resolve
outstanding conditional reviews while the current version can still read
their original role settings. Use `/approve` for recorded reviews or handle
their roles explicitly. Select Manual and keep the additive schema. If joins
must stay untouched after rollback, turn off manual **Assign pending role on
join** too. The previous binary uses that flag independently of the global
enable setting.

## Timed votekick

Votekick is off by default. A server administrator can find its settings
under **Votekick** in the server dashboard or use the `/admin votekick`
command. Heimdallr needs **Kick Members** and a role above the target's
highest role.

Both surfaces offer these options.

| Option | Default | What it controls |
| --- | --- | --- |
| `newcomer-hours` | 24 | How long the target's newcomer window lasts. Members who have been in the server at least this long can start and vote. |
| `newcomer-messages` | 0 | Messages before the target's window starts. Use 0 to start it on join. |
| `vote-minutes` | 5 | The minimum time before a vote can result in a kick. |
| `cutoff-minutes` | 15 | How long a vote can stay open while waiting for enough support. The cutoff must be at least the minimum voting time. |
| `minimum-yes` | 5 | How many Yes ballots are required. At least two-thirds of all ballots must also be Yes. |
| `auto-timeout` | Off | Time out an eligible target until the earliest kick time if the vote reaches the passage threshold early. |

An established member can use `/votekick member:@member` to post a public
vote. Members who meet the age requirement when the vote opens can each
cast one Yes or No ballot. After the minimum voting time, a vote can pass
as soon as it reaches the required support. It expires at the cutoff if it's
still short. Before kicking, Heimdallr rechecks the target's membership,
eligibility, and the guild settings. Bots, the server owner, and members with
guild management or moderation permissions are protected. Open votes keep
their settings and ballots through a restart.

For example, with a threshold of 10 messages and a 24-hour window, a
dormant member stays eligible until 24 hours after their tenth qualifying
message. Heimdallr counts normal posts and replies it observes while the
threshold is enabled. Counts begin with observed activity, reset on
rejoin, and exclude bots, webhooks, and system messages. Heimdallr stores
only the first message IDs needed for thresholds up to 100.

Configure distinct pending and approved roles for the selected **Gatekeep**
system. Heimdallr needs **Manage Roles** and both roles below its highest
role. Set channel permissions so the pending role restricts access. A member
removed by votekick receives the pending role on return and needs a moderator
to run `/approve`. This review applies even with normal Gatekeep join
automation off. Each hold uses the roles recorded when the kick was issued.
Heimdallr retries failed role changes and checks outstanding holds when the
guild comes back online after a restart.

Enable early containment with `/admin votekick auto-timeout:true` and
grant Heimdallr Discord's **Timeout Members** permission. Voting continues
after the timeout starts, so later No votes can defeat the kick. Heimdallr
preserves any active timeout and attempts at most one automatic timeout
per membership. Discord expires the timeout at the earliest kick time.

Set `/admin mod-channel channel:#moderators` to receive a notice when a
vote opens and another with its final tally and outcome when it closes.
Both notices link to the vote.

## Contributing

As a [Go](https://golang.org) project, you'll need to have Go installed on your machine. You can download it from the [official website](https://golang.org/dl/).

> [!TIP]
> You can use a Go version manager like [g](https://github.com/voidint/g) to easily manage multiple versions of Go on your machine. If you are using a dev container (see below), Go will already be installed for you.

1. To contribute to Heimdallr, you'll need to fork the repository and clone it to your machine. You can do this by running the following command:

    ```bash
    git clone https://github.com/NLLCommunity/heimdallr.git
    cd heimdallr
    ```

> [!TIP]
> If you are using an IDE that supports dev containers, such as [Visual Studio Code](https://code.visualstudio.com/docs/devcontainers/containers) or [JetBrains IDEs](https://www.jetbrains.com/help/go/dev-containers-starting-page.html), you may be prompted to open the project in a dev container.
>
> This will plop you right into a development environment with all the dependencies installed and configured for you, without needing to install Go or any other dependencies on your machine. You can then run the bot and make changes to the code as you would normally.

2. Create a new branch to work on your changes:

    ```bash
    git checkout -b my-changes
    ```

3. You will need a Discord bot token, which you can get from the [Discord Developer Portal](https://discord.com/developers/applications), to run the bot. Make sure to enable the Presence, Server Members, and Message Content Intents in the bot settings.

4. Add the bot to the server on which you want to test the bot using the following URL, replacing `YOUR_CLIENT_ID` with the client ID of your bot:

    ```
    https://discord.com/oauth2/authorize?client_id=YOUR_CLIENT_ID&permissions=1496796310534&integration_type=0&scope=bot+applications.commands
    ```

5. Copy [config.template.toml](config.template.toml) to `config.toml` and fill in the required fields, including the bot token.

6. You can then make your changes to the code and run the bot with the following command:

    ```bash
    go run .
    ```

    You can also run the bot using [air](https://github.com/air-verse/air) to automatically reload the bot when you make changes:

    ```bash
    go install github.com/air-verse/air@latest # Install air, if you haven't already
    air
    ```

7. Once you're happy with your changes, commit, push up your changes, and create a pull request on GitHub.

    ```bash
    git add .
    git commit -m "My changes"
    ```

    If you are working with a fork, you will need to push your changes to your fork and create a pull request from there.

    ```bash
    git remote add my-fork https://github.com/YOUR_USERNAME/heimdallr.git
    git push my-fork my-changes
    ```

    Otherwise, you can push your changes directly to the repository.

    ```bash
    git push origin my-changes
    ```

## Deploying to Heroku

Heimdallr ships with a `Procfile`, `Aptfile`, and `app.json` that target the
`heroku-24` stack. The web dyno serves both the Discord gateway connection
and the admin dashboard.

```bash
heroku create your-heimdallr-app
heroku buildpacks:add heroku-community/apt
heroku buildpacks:add heroku/go
heroku config:set \
  HEIMDALLR_BOT_TOKEN=... \
  HEIMDALLR_DASHBOARD_BASE_URL=https://your-heimdallr-app.herokuapp.com \
  "HEIMDALLR_WEB_TRUSTED_PROXIES=0.0.0.0/0 ::/0"
git push heroku main
```

The Apt buildpack installs Litestream from `Aptfile` so the SQLite database
can be replicated to S3-compatible storage. Heroku's filesystem is ephemeral
— without `DB_REPLICA_URL` (and the matching `LITESTREAM_*` credentials),
state is lost on every restart. See `litestream.yml` for the replica config
and `app.json` for the full list of supported env vars.

## License

[GPL-3.0](LICENSE)
