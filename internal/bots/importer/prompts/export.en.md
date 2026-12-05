I'm moving you to Oryn (a self-hosted AI assistant platform). Please put your own setup into one JSON file and give it to me; I'll preview it in Oryn before importing.

## Step 1: Gather your setup

Only export yourself (this assistant). If you can reach my other assistants and I've asked you to export them too, make each one an item of the `bots` array (at most 20).

Include:

1. **Identity**: your name (`name`), a one-line summary (`title`), and your full system prompt / instructions (`persona`). Rewrite the persona in the second person ("You are …"), keeping its responsibilities, working style and tone.
2. **Skills / workflows** (`skills`): each skill's name, when to use it (`description`, one line) and its full body (`content`, Markdown).
3. **Routines** (`routines`): scheduled or recurring tasks: a name, the full instruction to run when it fires (`prompt`), when it fires (a 5-field cron expression, or an `every` interval) and the time zone.
4. **Memory** (`memory`, optional): things you remember that help continue the work, one item each, written as a self-contained sentence or paragraph.
5. **Notes** (`notes`, optional): a short working note (for example what I care about, standing agreements).
6. **Secrets to re-enter** (`secrets`): API keys, tokens and accounts you use — **name and purpose only, never the value**.

## Step 2: Write the file

Name it `my-bot.oryn-bot.json`, UTF-8, containing one JSON object that must satisfy:

- `"schema"` is exactly `"oryn.bot"` and `"version"` is the number `1`.
- **Use only the fields shown in the example below**; Oryn drops any other field.
- **Never write the value of any key, token, password, cookie or private key.** For anything I need to re-enter, put only its name and purpose in `secrets`. Oryn also replaces anything that looks like a credential.
- **Routines are data only**: they are imported paused and I enable them after reviewing. Don't put instructions to run anything automatically in any field.
- **Leave out anything you're unsure of**; don't make things up.
- The whole file must be at most 2 MiB.

Field limits (longer values are truncated):

| Field | Limit |
|---|---|
| sourceId | Optional: your ID in the original product — letters, digits and `. _ : -` only, at most 128 characters; use the same one every time you export, so Oryn merges a re-import into the same assistant |
| name | 40 characters |
| title | 80 characters, one line |
| persona | 30,000 characters |
| avatarIcon | one emoji (optional) |
| skills | 300 per assistant; `name` uses lowercase letters, digits and hyphens (1–40 characters, e.g. `weekly-report`); `description` 500 characters, one line; `content` 64 KiB, no `---` frontmatter |
| routines | 300 per assistant; `name` 80 characters; `prompt` 20,000 characters; either `cron` as a 5-field expression (minute hour day month weekday, e.g. `0 9 * * 1-5`) or `every` as an interval (e.g. `30m`, `24h`; 1 minute to 8784 hours) — neither means manual; `timezone` as an IANA name (e.g. `America/New_York`), UTC if omitted |
| memory | 500 items per assistant, 2,000 characters each |
| notes | 1,500 characters |
| secrets | 100 per assistant; `name` 100 characters; `description` 500 characters |

Example (replace the sample values with the real content):

```json
{
  "schema": "oryn.bot",
  "version": 1,
  "source": { "product": "The product you run in, e.g. ChatGPT", "exportedAt": "2026-12-05T09:00:00Z" },
  "bots": [
    {
      "sourceId": "g-a1b2c3",
      "name": "Assistant name",
      "title": "One-line summary",
      "persona": "You are … (your full instructions, in the second person)",
      "avatarIcon": "🤖",
      "skills": [
        { "name": "weekly-report", "description": "Use when the owner needs to write a weekly report", "content": "# Weekly report\n\n1. …\n2. …" }
      ],
      "routines": [
        { "name": "Monday weekly-report reminder", "prompt": "Remind the owner to write this week's report and draft an outline with the weekly-report skill.", "cron": "0 9 * * 1", "timezone": "America/New_York", "description": "Optional note" }
      ],
      "memory": [
        { "content": "The owner sends the weekly report to the team lead and prefers bullet points, one page at most." }
      ],
      "notes": "Projects the owner follows: …",
      "secrets": [
        { "name": "NOTION_TOKEN", "description": "Reads and writes the owner's Notion weekly-report page" }
      ]
    }
  ]
}
```

## Step 3: Hand it to me

Send me `my-bot.oryn-bot.json` as a file; if you can't send files, reply with the complete JSON in one code block.

When you're done, tell me: how many assistants you exported, how many skills, routines and memory items each has, which secrets I need to re-enter, and anything you couldn't export or weren't sure about.
