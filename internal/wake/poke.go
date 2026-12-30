package wake

import (
	"strings"

	"github.com/iMUngHee/pager/internal/display"
)

// PokeSentinel marks a prompt as pager's own wake poke rather than something a
// person typed.
//
// A poke arrives through the host's message-injection path, so the receiving
// session's UserPromptSubmit hook fires with a non-empty prompt — which is
// indistinguishable, at the hook boundary, from the user pressing enter. That
// matters because a user prompt ends the preceding exchange and resets the
// session's causal epoch. Letting a poke do that would hand the sender control
// of the recipient's causal state, and would drop the recipient's inbound
// pointer so its next reply loses its causal attribution.
//
// The sentinel travels in the poke body and hookio checks for it.
//
// Spoofing it is possible and uninteresting: suppressing the reset keeps the
// recipient's replies at their real causal depth and preserves the epochs
// used to identify a repeated idle exchange.
const PokeSentinel = "[pager-poke]"

// PokeRecoveryHint is shared by the sender and the hook's standalone-poke
// check, so adding user text after a poke never turns it into a blocked prompt.
//
// It is kept to one short clause because every poke repeats it, and the hook
// normally renders the mail on the same turn anyway.
const PokeRecoveryHint = " If mail is missing, run msg_list."

// legacyPokeRecoveryHint is the hint binaries up to 0.8.0 send. An MCP server
// keeps running the binary it started with, so after an upgrade its pokes
// still end this way, and a Codex queue may hold some from before.
const legacyPokeRecoveryHint = " If it is not shown with this turn, run msg_list (or `pager ls`, which shows it without marking it read)."

// PokeBody is the one line the recipient sees before its hook renders the mail.
//
// It deliberately carries no message text. The hook renders the batch on the
// same turn, with the budget and truncation rules that live in one place, and a
// second copy here would be a second delivery path.
//
// The sentinel keeps this from resetting the recipient's causal chain; see
// PokeSentinel. The recovery hint names msg_list rather than `pager ls`
// because only msg_list records that the mail was read — following a hint to
// `pager ls` would show the message and then have the next hook inject it
// again.
//
// tool is the sender's host ("claude" or "codex"), "human" for mail a person
// sent, and may be "". It comes after the label, which the sender chooses, so a
// label cannot stand in for it. It is named because the receiving host wraps the poke in its own framing — Claude Code
// says "another Claude session sent a message" whatever the sender runs under —
// so without it a Codex sender reads as Claude.
func PokeBody(alias, label, tool string) string {
	from := display.Label(label)
	if from == "" {
		from = "another session"
	}
	if tool != "" {
		from += " (" + display.Label(tool) + " session)"
	}
	return "pager: new mail for " + display.Label(alias) + " from " + from + ". " + PokeSentinel +
		PokeRecoveryHint
}

// IsPokePrompt recognizes a complete generated notification, not user text
// quoting the marker or appending an instruction to the notification.
func IsPokePrompt(text string) bool {
	text = strings.TrimSpace(text)
	return strings.HasPrefix(text, "pager: new mail for ") &&
		strings.Contains(text, PokeSentinel) &&
		(strings.HasSuffix(text, PokeRecoveryHint) || strings.HasSuffix(text, legacyPokeRecoveryHint)) &&
		!strings.ContainsAny(text, "\r\n")
}
