package gatekeep

import (
	"fmt"
	"reflect"
	"time"

	"github.com/NLLCommunity/heimdallr/model"
)

const InputAvailabilityHelp = "Optional values can be nil. Use available[\"server_tag\"] to check whether Discord supplied a value or confirmed absence. A required field that remains unavailable sends the member to review."
const InputSourcesHelp = "Inputs come from the join event and the public Get User and Get Guild Member endpoints. Rules use the same field names for every member."

type InputField struct {
	Path        string
	Description string
	Type        string
	Nullable    bool
}

// InputFields returns the field reference used by the rule editor.
func InputFields() []InputField {
	typ := reflect.TypeFor[Input]()
	fields := make([]InputField, 0, typ.NumField())
	for i := range typ.NumField() {
		field := typ.Field(i)
		fieldType := field.Type
		nullable := fieldType.Kind() == reflect.Pointer
		if nullable {
			fieldType = fieldType.Elem()
		}
		label := fieldType.String()
		switch {
		case fieldType == reflect.TypeFor[time.Duration]():
			label = "duration"
		case fieldType.Kind() == reflect.Slice:
			label = "list of strings"
		case fieldType.Kind() == reflect.Map:
			label = "map of field names to booleans"
		}
		fields = append(fields, InputField{Path: field.Tag.Get("expr"), Type: label, Nullable: nullable, Description: field.Tag.Get("help")})
	}
	return fields
}

// ExampleRules are editor suggestions. They become rules only when explicitly added.
func ExampleRules() []model.GatekeepRule {
	return []model.GatekeepRule{
		{Name: "Account under 30 days old", Enabled: true, Expression: `account_age < duration("30d")`},
		{Name: "Promotional name", Enabled: true, Expression: `any(names, lower(#) matches "free[ _-]*nitro")`},
		{Name: "Name quarantined by AutoMod", Enabled: true, Expression: `automod_quarantined_username`},
	}
}

func RuleLimitsHelp() string {
	return fmt.Sprintf("Up to %d rules, %d bytes and %d syntax nodes per expression, and %d levels of nested collection predicates. Each evaluation has a VM allocation budget of %d accounted units.",
		MaxRules, MaxExpressionBytes, MaxExpressionNodes, MaxPredicateDepth, RuleMemoryBudget)
}
