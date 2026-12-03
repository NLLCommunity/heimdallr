package gatekeep

const TemplateValue = "{{value}}"

type RuleTemplate struct {
	Name       string
	Expression string
	InputLabel string
	Default    string
	Numeric    bool
}

var RuleTemplates = []RuleTemplate{
	{Name: "Account age", Expression: "member.account_age_days > " + TemplateValue,
		InputLabel: "Account age must exceed this many days", Default: "30", Numeric: true},
	{Name: "Exclude exact name", Expression: `none([member.username, member.display_name, member.nickname], # != "" && equal_fold(#, ` + TemplateValue + "))",
		InputLabel: "Exact name to exclude", Default: "example"},
	{Name: "Exclude name pattern", Expression: `none([member.username, member.display_name, member.nickname], # != "" && # matches ` + TemplateValue + ")",
		InputLabel: "Regex pattern to exclude", Default: "(?i)^example$"},
	{Name: "Infraction severity", Expression: "infraction_score() <= " + TemplateValue,
		InputLabel: "Maximum infraction score", Default: "1", Numeric: true},
	{Name: "Previous recorded kick", Expression: "!has_recorded_kick()"},
}
