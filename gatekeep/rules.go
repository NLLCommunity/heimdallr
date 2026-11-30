package gatekeep

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/expr-lang/expr/file"
	"github.com/expr-lang/expr/vm"
	"github.com/google/uuid"

	"github.com/NLLCommunity/heimdallr/model"
)

type RuleIssue struct {
	RuleID     string
	RuleName   string
	RuleNumber int
	Line       int
	Column     int
	Message    string
}

func (i RuleIssue) Error() string {
	label := "Ruleset"
	if i.RuleNumber > 0 {
		label = fmt.Sprintf("Rule %d (%s)", i.RuleNumber, i.RuleName)
	}
	if i.Line > 0 {
		label += fmt.Sprintf(" at %d:%d", i.Line, i.Column)
	}
	return label + ": " + i.Message
}

type compiledRule struct {
	Rule    model.GatekeepRule
	program *vm.Program
	inputs  []string
}

type CompiledRules struct {
	rules  []compiledRule
	issues []RuleIssue
}

// CompileRules validates every submitted rule, including disabled ones.
// The returned rules carry normalized names and IDs for new rules.
func CompileRules(rules []model.GatekeepRule) CompiledRules {
	var policy CompiledRules
	if len(rules) > MaxRules {
		policy.issues = []RuleIssue{{Message: fmt.Sprintf("at most %d rules are allowed", MaxRules)}}
		return policy
	}
	ids := make(map[string]bool, len(rules))
	names := make([]string, 0, len(rules))
	for position, rule := range rules {
		rule.Name = strings.TrimSpace(rule.Name)
		if rule.ID == "" {
			rule.ID = uuid.NewString()
		}
		entry := compiledRule{Rule: rule}
		id, idErr := uuid.Parse(rule.ID)
		var err error
		switch {
		case idErr != nil || id.String() != rule.ID:
			err = errors.New("rule ID must be a canonical UUID")
		case ids[rule.ID]:
			err = errors.New("duplicate rule ID")
		case rule.Name == "":
			err = errors.New("rule name is required")
		case slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(name, rule.Name) }):
			err = errors.New("rule name is already in use")
		case strings.TrimSpace(rule.Expression) == "":
			err = errors.New("expression is required")
		default:
			entry.program, entry.inputs, err = compileExpression(rule.Expression)
		}
		ids[rule.ID] = true
		names = append(names, rule.Name)
		policy.rules = append(policy.rules, entry)
		if err != nil {
			issue := RuleIssue{RuleID: rule.ID, RuleName: rule.Name, RuleNumber: position + 1, Message: err.Error()}
			var located *file.Error
			if errors.As(err, &located) {
				issue.Line, issue.Column, issue.Message = located.Line, located.Column+1, located.Message
			} else if entry.program == nil && strings.Contains(issue.Message, "expected") {
				issue.Line, issue.Column = 1, 1
			}
			policy.issues = append(policy.issues, issue)
		}
	}
	return policy
}

// NormalizedRules returns the submitted rules in editor order with stable IDs.
func (p CompiledRules) NormalizedRules() []model.GatekeepRule {
	rules := make([]model.GatekeepRule, len(p.rules))
	for i, entry := range p.rules {
		rules[i] = entry.Rule
	}
	return rules
}

func (p CompiledRules) Issues() []RuleIssue {
	return slices.Clone(p.issues)
}
