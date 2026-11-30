// Package gatekeep implements Heimdallr's admission systems and conditional
// rules over a typed snapshot of public Discord data.
//
// InputFields lists the flat rule inputs shared by admission and preview.
// They cover names, account age, bot status, the displayed primary-server
// tag, and the rejoin and AutoMod quarantine signals.
//
// Optional text uses nil for confirmed absence. The available map reports
// availability by field name. If a referenced field stays unavailable
// after public Discord enrichment, the rule requires moderator review.
// Account age uses one clock reading for the whole ruleset.
//
// Discord IDs and membership join time are used internally to verify the
// current membership. The rule inputs exclude roles, raw flags, cosmetic
// metadata, membership screening, and OAuth-only data.
//
// ExampleRules includes named age, name, and quarantine checks. A true
// result is a reason for review. RuleLimitsHelp, RuleSyntaxHelp, and RuleFunctionHelp describe
// the expression limits and available operations. Each rule has a VM
// allocation budget measured in accounted units. This is separate from Go
// heap usage and elapsed time.
package gatekeep
