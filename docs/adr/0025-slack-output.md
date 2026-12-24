# ADR-0025: Print a Slack message, do not post it

Date: 24 Dec 2026 · Status: accepted

## Context

During an incident the team is in a chat channel, so v0.4 includes output that
fits there (`docs/PLAN.md` §7). The Markdown report does not: Slack's message
format (mrkdwn) has no tables or headings, writes links as `<url|label>`, and
Slack recommends at most 4,000 characters per message.

Text from sources also needs care. In a Slack message `<!channel>` alerts
everyone in the channel, and a pull request title can contain it.

## Decision

1. `--format slack` prints the text of one message. wasitus does not post it and
   takes no webhook URL or token: it stays read-only (ADR-0003), and somebody
   reads the text before a whole channel does. Redaction works as for the other
   formats.
2. The verdict and its reasons come first, then the timeline, up to three error
   groups, and the warnings. Warnings are included because the channel does not
   see stderr.
3. The message is at most 4,000 characters, counted after escaping. When the
   timeline is too long, changes and external events stay before symptoms, and
   later ones before earlier ones. Each section says how much it left out.
4. Error groups of the class with the most errors come first. By count alone,
   S2 (a provider outage) showed two `code` groups under an `EXTERNAL` verdict.
5. `&`, `<` and `>` are escaped, as Slack documents. That covers mentions and
   links. A backtick becomes an apostrophe, because it could open a code block
   that swallows the lines after it.

## Consequences

- The text is made for Slack's API (`chat.postMessage` or an incoming webhook).
  Slack does not document how its message box treats pasted `<url|label>` links
  or `&lt;`, so they may show as raw text there.
- Slack has no escape for `*`, `_` and `~`. A title with a pair of them can show
  as bold, italic or struck through. It cannot alert anyone or add a link.
- Do not send it with `link_names` or `parse: full`: they turn plain `@name` and
  `#channel` text back into mentions and links.
- Not tested against a real Slack workspace. The rules come from Slack's
  documentation, read on 24 Dec 2026.

## Alternatives considered

- **Posting to a webhook.** One step fewer for the user, but a secret to manage
  and a way to send a wrong or unredacted report to everyone at once.
- **Slack's `markdown` block**, which accepts tables and headings, up to 12,000
  characters. The current Markdown report could be sent in one. Slack does not
  say whether incoming webhooks accept it, and a wide table is hard to read on a
  phone, where many people first see an incident.
- **Block Kit JSON.** Better layout, but it only works through the API, is hard
  to check by eye before sending, and ties the output to one product's schema.
