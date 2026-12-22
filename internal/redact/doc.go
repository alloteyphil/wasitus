// Package redact removes known patterns of personal data and secrets from free
// text before anything is rendered (docs/ARCHITECTURE.md, sections 7 and 11).
// Names and other details in prose stay: see "Known limits".
//
// New returns a Redactor; String redacts one text and Map redacts the values
// of a map (a value whose key names a secret is replaced whole). Matches are
// replaced by fixed placeholders: [email], [phone], [card] and [token]. The
// placeholders are brackets and lower-case letters only, so no pattern can
// match them again, which makes String idempotent. A nil *Redactor redacts
// nothing, so callers can pass nil to switch redaction off.
//
// # What is redacted
//
//   - Passwords in URLs: in scheme://user:password@host only the password
//     becomes [token].
//   - Bearer tokens: the value after "Bearer" (RFC 6750 characters). A short
//     word made of letters only is prose and is kept ("Bearer token expired",
//     `Bearer realm="lab"`); the search then restarts at that word, so
//     "Bearer Bearer <token>" still loses the token.
//   - JWTs: three base64url segments, the first starting with eyJ (the
//     signature may be empty).
//   - GitHub tokens: ghp_, gho_, ghu_, ghs_ and ghr_ followed by at least 20
//     letters or digits, and github_pat_ tokens.
//   - AWS access key IDs: AKIA or ASIA followed by 16 upper-case letters or
//     digits.
//   - Other secrets with a known shape: PEM private key blocks (also when cut
//     short after BEGIN), Slack xox[abprs]- tokens, Stripe sk_/rk_ live and
//     test keys, Google AIza API keys, and Slack webhook paths.
//   - Credentials in a URL query string: the value of X-Amz-Signature,
//     X-Amz-Credential, X-Amz-Security-Token, X-Goog-Signature, sig,
//     signature, key, api_key and access_token.
//   - Secret key/value pairs: the value in key=value, key: value, key =>
//     value, "key": "value" and JSON-escaped \"key\":\"value\", where the
//     key contains token, secret, password, passwd, pwd, passphrase,
//     private_key, api_key, apikey, api-key or authorization (any case).
//     "pass" and "credentials" alone are not secret words: they are too
//     common in prose (passed, invalid credentials). A leading HTTP auth scheme is kept
//     ("Authorization: Basic [token]"). Keys right after '/' or '@' are host
//     names or paths, not keys (https://secrets.lab:8200).
//   - Email addresses, except file names that look like one (logo@2x.png).
//   - Phone numbers: '+' then 7 to 15 digits (E.164), and national numbers
//     with a trunk 0 then a non-zero digit, 10 or 11 digits in at most four
//     groups (024 123 4567, 0244123456). Groups may be joined by single
//     spaces, dashes or dots. Also bracketed area codes ((024) 123 4567,
//     +1 (415) 555-0100, +44 (0)20 7946 0958), and MSISDNs without '+' as
//     mobile-money logs write them: 00 then 9 to 14 digits, or an African
//     (2xx) country code then 8 to 10 digits (233241234567).
//   - Card numbers: 13 to 19 digits starting with 2 to 9 that pass the Luhn
//     check, ungrouped or as four digits then groups of three to six.
//
// When numbers follow each other with only a space or a dash between them, as
// a phone number and a card number may, they are read so that no part of the
// card is taken for the phone number and left half visible.
//
// # What is kept on purpose
//
// Output full of false positives is useless, so numbers are judged as whole
// runs of digit groups that stand on their own. Kept: timestamps and dates,
// durations (1005ms), HTTP status codes, versions (v1.4.0, 1.47.0), IP
// addresses and ports, decimals (0.0244123456), IDs that glue digits to
// letters (ord_000123, INV-2026-0244123456, ch_000042), trace and span IDs,
// short numbers and amounts (2500, 50,000.00), and URLs without credentials.
// The user@host of a remote is a login, not a mailbox, and is kept
// (ssh://git@github.com/org/repo, git@github.com:org/repo.git), as is a
// host:port whose name happens to contain a secret word (secrets.lab:8200).
//
// # Known limits
//
// Redaction is a safety net, not a guarantee:
//   - Secrets with no known prefix and no secret-sounding key (a random API
//     key alone in a sentence) are not found.
//   - Phone numbers written without '+', a trunk 0 or brackets, such as
//     415-555-0100, are not found, nor are bare numbers outside Africa
//     (14155550100), because a bare 11-13 digit number is as likely an ID or
//     a millisecond timestamp; card numbers split by dots or non-breaking
//     spaces are missed too. Bare 2xx-prefixed 11-13 digit IDs are
//     over-redacted as phone numbers.
//   - Several numbers in a row, with only spaces or dashes between them, can
//     be split in the wrong place when the end of one and the start of the
//     next happen to pass the Luhn check or look like a phone number. A few
//     digits of a phone or card number may then stay visible.
//   - An unquoted secret value ends at the first space, comma, semicolon,
//     ampersand or quote.
//   - Names, postal addresses and other personal data in prose are not
//     detected. Email addresses are ASCII only (josé@example.com is missed).
//   - Not covered: HTTP Digest authorization parameters, Cookie and
//     Set-Cookie headers, URL-encoded keys (password%3D...), JSON escaped
//     more than once, and URL passwords containing '/' or '@'. A five-part
//     JWE is only partly redacted.
//   - Secrets glued to a word (my_ghp_..., card_4111...) are not found.
//   - Some values are over-redacted: counts named like secrets
//     (max_tokens=4096), a '+' followed by 7 to 15 digits (read as a phone
//     number), and 13- to 19-digit IDs that happen to pass the Luhn check
//     (read as card numbers).
//   - A digits-only value glued to its key by a bare ':' is taken for a
//     host:port and kept, so "password:123456" is not redacted (with a blank,
//     "password: 123456", it is).
package redact
