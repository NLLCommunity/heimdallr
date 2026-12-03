package gatekeep

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/vm"

	"github.com/NLLCommunity/heimdallr/audit"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
)

const (
	MaxRules           = 16
	MaxExpressionBytes = 2048
	maxRuleNameBytes   = 48
	maxInfractionDates = 256
)

type ruleMember struct {
	Username        string     `expr:"username"`
	DisplayName     string     `expr:"display_name"`
	HasCustomAvatar bool       `expr:"has_custom_avatar"`
	CreatedAt       *time.Time `expr:"created_at"`
	AccountAgeDays  *float64   `expr:"account_age_days"`
	Nickname        string     `expr:"nickname"`
	DidRejoin       bool       `expr:"did_rejoin"`
	IsTimedOut      bool       `expr:"is_timed_out"`
	TimeoutUntil    *time.Time `expr:"timeout_until"`
}

type ruleEnvironment struct {
	Member          ruleMember                  `expr:"member"`
	HasRole         func(string) (bool, error)  `expr:"has_role"`
	InfractionCount func() (int64, error)       `expr:"infraction_count"`
	InfractionDates func() ([]time.Time, error) `expr:"infraction_dates"`
	InfractionScore func() (float64, error)     `expr:"infraction_score"`
	HasRecordedKick func() (bool, error)        `expr:"has_recorded_kick"`
	LastKickAt      func() (*time.Time, error)  `expr:"last_kick_at"`
	LastTimeoutAt   func() (*time.Time, error)  `expr:"last_timeout_at"`
	EqualFold       func(string, string) bool   `expr:"equal_fold"`
}

func newRuleEnvironment(guildID snowflake.ID, member discord.Member, evaluatedAt time.Time) ruleEnvironment {
	userID := member.User.ID
	input := ruleMember{
		Username:        member.User.Username,
		DisplayName:     utils.RefDefault(member.User.GlobalName, ""),
		HasCustomAvatar: member.User.Avatar != nil,
		Nickname:        utils.RefDefault(member.Nick, ""),
		DidRejoin:       member.Flags.Has(discord.MemberFlagDidRejoin),
	}
	if userID != 0 {
		input.CreatedAt = new(userID.Time())
		if member.JoinedAt != nil && !member.JoinedAt.Before(*input.CreatedAt) {
			input.AccountAgeDays = new(member.JoinedAt.Sub(*input.CreatedAt).Hours() / 24)
		}
	}
	if until := member.CommunicationDisabledUntil; until != nil && until.After(evaluatedAt) {
		input.IsTimedOut = true
		input.TimeoutUntil = until
	}

	lastKick := sync.OnceValues(func() (*time.Time, error) {
		return model.GetLastRecordedKick(guildID, userID)
	})
	return ruleEnvironment{
		Member: input, EqualFold: strings.EqualFold,
		HasRole: func(roleID string) (bool, error) {
			id, err := snowflake.Parse(roleID)
			if err != nil || id == 0 {
				return false, fmt.Errorf("has_role requires a Discord role ID")
			}
			return slices.Contains(member.RoleIDs, id), nil
		},
		InfractionCount: sync.OnceValues(func() (int64, error) {
			return model.CountUserInfractions(guildID, userID)
		}),
		InfractionDates: sync.OnceValues(func() ([]time.Time, error) {
			return model.GetGatekeepInfractionDates(guildID, userID, maxInfractionDates)
		}),
		InfractionScore: sync.OnceValues(func() (float64, error) {
			settings, err := model.GetGuildSettings(guildID)
			if err != nil {
				return 0, err
			}
			return model.GetUserTotalInfractionWeight(guildID, userID, settings.InfractionHalfLifeDays)
		}),
		HasRecordedKick: func() (bool, error) {
			timestamp, err := lastKick()
			return timestamp != nil, err
		},
		LastKickAt: lastKick,
		LastTimeoutAt: sync.OnceValues(func() (*time.Time, error) {
			return model.LatestAuditTargetEvent(guildID, userID, string(audit.EventMemberTimeoutAdd))
		}),
	}
}

type ruleInspection struct {
	usesPrivateInput bool
	err              error
}

func (inspection *ruleInspection) Visit(node *ast.Node) {
	switch n := (*node).(type) {
	case *ast.IdentifierNode:
		switch n.Value {
		case "has_recorded_kick", "last_kick_at", "infraction_score":
			inspection.usesPrivateInput = true
		case "$env":
			inspection.err = fmt.Errorf("use the documented inputs directly")
		}
	case *ast.MemberNode:
		if n.Method || n.Nature().Method {
			inspection.err = fmt.Errorf("method access is unavailable")
		}
	case *ast.CallNode:
		if !allowedRuleCall(n.Callee) {
			inspection.err = fmt.Errorf("call the documented functions directly")
		}
	case *ast.BinaryNode:
		if n.Operator == ".." {
			inspection.err = fmt.Errorf("range literals are unavailable")
		}
	case *ast.PredicateNode:
		// Nested collection operations can exceed the allocation budget's
		// CPU bounds even when the inner predicates allocate nothing.
		var nested nestedPredicate
		ast.Walk(&n.Node, &nested)
		if nested {
			inspection.err = fmt.Errorf("nested collection predicates are unavailable")
		}
	}
}

func allowedRuleCall(callee ast.Node) bool {
	name, ok := callee.(*ast.IdentifierNode)
	if !ok {
		return false
	}
	switch name.Value {
	case "has_role", "infraction_count", "infraction_dates", "infraction_score",
		"has_recorded_kick", "last_kick_at", "last_timeout_at", "equal_fold":
		return true
	default:
		return false
	}
}

type nestedPredicate bool

func (nested *nestedPredicate) Visit(node *ast.Node) {
	if _, ok := (*node).(*ast.PredicateNode); ok {
		*nested = true
	}
}

func compileRule(rule model.GatekeepRule) (*vm.Program, bool, error) {
	var inspection ruleInspection
	options := []expr.Option{
		expr.Env(ruleEnvironment{}), expr.AsBool(), expr.WarnOnAny(),
		expr.MaxNodes(256), expr.Optimize(false), expr.DisableAllBuiltins(),
		expr.Patch(&inspection),
	}
	for _, name := range []string{"all", "any", "none", "count", "filter", "len", "lower", "upper", "trim", "date", "duration", "now", "abs", "int", "float"} {
		options = append(options, expr.EnableBuiltin(name))
	}
	program, err := expr.Compile(rule.Expression, options...)
	if err == nil {
		err = inspection.err
	}
	return program, inspection.usesPrivateInput, err
}

// ValidateRules checks all expressions and returns the enabled rule names
// that may appear in a member-facing notice.
func ValidateRules(rules []model.GatekeepRule) ([]string, error) {
	if len(rules) > MaxRules {
		return nil, fmt.Errorf("use at most %d rules", MaxRules)
	}
	var memberFacingNames []string
	for index, rule := range rules {
		if strings.TrimSpace(rule.Name) == "" || len(rule.Name) > maxRuleNameBytes || strings.ContainsFunc(rule.Name, unicode.IsControl) {
			return nil, fmt.Errorf("rule %d needs a name of up to %d bytes without control characters", index+1, maxRuleNameBytes)
		}
		if len(rule.Expression) > MaxExpressionBytes {
			return nil, fmt.Errorf("rule %q exceeds %d expression bytes", rule.Name, MaxExpressionBytes)
		}
		_, usesPrivateInput, err := compileRule(rule)
		if err != nil {
			return nil, fmt.Errorf("rule %d (%q): %w", index+1, rule.Name, err)
		}
		if rule.Enabled && !usesPrivateInput {
			memberFacingNames = append(memberFacingNames, rule.Name)
		}
	}
	return memberFacingNames, nil
}

type RuleDecision struct {
	Admit              bool
	FailedPublicRules  []string
	FailedPrivateRules []string
	Errors             []error
}

func EvaluateRules(guildID snowflake.ID, member discord.Member, rules []model.GatekeepRule) RuleDecision {
	var decision RuleDecision
	if len(rules) > MaxRules {
		decision.Errors = append(decision.Errors, fmt.Errorf("stored policy exceeds %d rules", MaxRules))
		return decision
	}
	env := newRuleEnvironment(guildID, member, time.Now())
	enabled := 0
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		enabled++
		if len(rule.Expression) > MaxExpressionBytes {
			decision.Errors = append(decision.Errors, fmt.Errorf("stored rule %q exceeds %d expression bytes", rule.Name, MaxExpressionBytes))
			continue
		}
		program, usesPrivateInput, err := compileRule(rule)
		if err != nil {
			// A policy saved through the dashboard has already compiled.
			// If storage contains a bad rule, omit its label from notices.
			decision.Errors = append(decision.Errors, fmt.Errorf("rule %q: %w", rule.Name, err))
			continue
		}
		machine := vm.VM{MemoryBudget: 16384}
		result, err := machine.Run(program, env)
		if err != nil {
			decision.Errors = append(decision.Errors, fmt.Errorf("rule %q: %w", rule.Name, err))
		} else if result == true {
			continue
		}
		if usesPrivateInput {
			decision.FailedPrivateRules = append(decision.FailedPrivateRules, rule.Name)
		} else {
			decision.FailedPublicRules = append(decision.FailedPublicRules, rule.Name)
		}
	}
	decision.Admit = enabled > 0 && len(decision.FailedPublicRules)+len(decision.FailedPrivateRules)+len(decision.Errors) == 0
	return decision
}
