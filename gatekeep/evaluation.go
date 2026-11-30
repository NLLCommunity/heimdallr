package gatekeep

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/expr-lang/expr/file"

	"github.com/NLLCommunity/heimdallr/model"
)

type RuleOutcome struct {
	RuleID   string
	RuleName string
	Matched  bool
	Err      error
}

type Evaluation struct {
	Approve  bool
	Outcomes []RuleOutcome
	Reasons  []model.GatekeepReason
}

func (p CompiledRules) NeededInputs() []string {
	paths := make(map[string]struct{})
	for _, entry := range p.rules {
		if entry.Rule.Enabled && entry.program != nil {
			for _, path := range entry.inputs {
				paths[path] = struct{}{}
			}
		}
	}
	return slices.Sorted(maps.Keys(paths))
}

func (p CompiledRules) Evaluate(input Input) Evaluation {
	var result Evaluation
	issues := make(map[int]RuleIssue, len(p.issues))
	for _, issue := range p.issues {
		if issue.RuleNumber == 0 {
			result.Reasons = append(result.Reasons, model.GatekeepReason{Error: issue.Message})
		}
		issues[issue.RuleNumber] = issue
	}
	for i, entry := range p.rules {
		outcome := RuleOutcome{RuleID: entry.Rule.ID, RuleName: entry.Rule.Name}
		if issue, invalid := issues[i+1]; invalid {
			outcome.Err = issue
		} else if entry.Rule.Enabled {
			outcome.Matched, outcome.Err = entry.evaluate(input)
		}
		if entry.Rule.Enabled {
			result.Outcomes = append(result.Outcomes, outcome)
		}
		if outcome.Matched || outcome.Err != nil {
			reason := model.GatekeepReason{RuleID: outcome.RuleID, RuleName: outcome.RuleName}
			if outcome.Err != nil {
				reason.Error = outcome.Err.Error()
			}
			result.Reasons = append(result.Reasons, reason)
		}
	}
	if len(result.Outcomes) == 0 && len(result.Reasons) == 0 {
		result.Reasons = []model.GatekeepReason{{Error: "no enabled rules"}}
	}
	result.Approve = len(result.Outcomes) > 0 && len(result.Reasons) == 0
	return result
}

func (r compiledRule) evaluate(input Input) (bool, error) {
	var missing []string
	for _, path := range r.inputs {
		if !input.Available[path] {
			missing = append(missing, path)
		}
	}
	if len(missing) != 0 {
		return false, fmt.Errorf("unavailable inputs: %s", strings.Join(missing, ", "))
	}
	matched, err := r.run(input)
	if err == nil {
		return matched, nil
	}
	// Runtime error messages can contain values from profile inputs. Keep the
	// cause where it contains no profile data, and the expression location.
	var located *file.Error
	if !errors.As(err, &located) {
		return false, errors.New("expression failed during evaluation")
	}
	message := "expression failed during evaluation"
	switch {
	case errors.Is(err, errInvalidDuration):
		message = errInvalidDuration.Error()
	case strings.Contains(located.Message, "memory budget"):
		message = "expression exceeded the memory budget"
	case strings.Contains(located.Message, "out of range"):
		message = "collection index out of range"
	case strings.Contains(located.Message, "divide by zero"):
		message = "division by zero"
	}
	return false, fmt.Errorf("%s at %d:%d", message, located.Line, located.Column+1)
}
