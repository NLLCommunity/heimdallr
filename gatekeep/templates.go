package gatekeep

type RuleTemplate struct {
	Name       string
	Expression string
}

var RuleTemplates = []RuleTemplate{
	{Name: "Account age", Expression: "member.account_age_days > 30"},
	{Name: "Exclude exact name", Expression: `none([member.username, member.display_name, member.nickname], # != "" && equal_fold(#, "example"))`},
	{Name: "Exclude name pattern", Expression: `none([member.username, member.display_name, member.nickname], # != "" && # matches "(?i)^example$")`},
	{Name: "Infraction severity", Expression: "infraction_score() <= 1"},
	{Name: "Previous recorded kick", Expression: "!has_recorded_kick()"},
}
