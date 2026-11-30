package gatekeep

type RuleHelpExample struct {
	Label       string
	Description string
	Example     string
}

func RuleSyntaxHelp() []RuleHelpExample {
	return []RuleHelpExample{
		{"Strings", "Use single or double quotes for text. Comparisons are case-sensitive.", `lower("NLL") == 'nll'`},
		{"Boolean checks", "Combine checks with && (and), || (or), and ! (not). Use parentheses to group conditions.", `!bot && (did_rejoin || automod_quarantined_username)`},
		{"Comparisons", "Use == and != for equality or <, <=, >, and >= for ordered values.", `account_age < duration("30d") && account_age >= duration("1d")`},
		{"Text checks", "Use contains, startsWith, and endsWith to look for literal text.", `"free-nitro" startsWith "free" && "free-nitro" contains "-"`},
		{"Regular expressions", "Use matches with a quoted regular expression. Add anchors to match the whole value.", `username matches "^[a-z]+$"`},
		{"Optional values", "Compare with nil to check for a confirmed unset value. Use ?? to supply a fallback for nil.", `(display_name ?? username) != "" && server_tag != nil`},
		{"Lists", "Use in to test whether a list contains a value. Indices start at zero.", `"promotional" in names && names[0] == username`},
		{"Predicates", "Inside a collection check, # is the current item.", `any(names, lower(#) contains "promo")`},
		{"Conditionals", "Use condition ? value_if_true : value_if_false to choose a value.", `(bot ? "bot" : "member") == "member"`},
		{"Arithmetic", "You can add and subtract durations in time checks.", `account_age + duration("12h") > duration("1w")`},
	}
}

func RuleFunctionHelp() []RuleHelpExample {
	return []RuleHelpExample{
		{"abs(number)", "Returns the absolute value.", `abs(-4) == 4`},
		{"all(list, predicate)", "Checks whether every item matches.", `all(["one", "two"], len(#) > 0)`},
		{"any(list, predicate)", "Checks whether at least one item matches.", `any(["one", "two"], # == "two")`},
		{"count(list[, predicate])", "Counts matching items, or counts true values when the predicate is omitted.", `count([true, false, true]) == 2`},
		{"date(text[, format[, timezone]])", "Parses a date or timestamp. The format and time zone are optional.", `date("2026-01-01") < date("2026-01-02")`},
		{"duration(text)", "Parses a duration using ns, us, µs, μs, ms, s, m, h, d, and w. A day is 24 hours and a week is 7 days. Combine units without spaces.", `duration("1w2d12h") == duration("228h")`},
		{"filter(list, predicate)", "Returns the items that match.", `filter(["one", "two"], # == "two") == ["two"]`},
		{"float(value)", "Converts numeric text or a number to a floating-point value.", `float("1.5") == 1.5`},
		{"int(value)", "Converts numeric text or a number to an integer.", `int("42") == 42`},
		{"len(value)", "Returns the length of text or a collection.", `len("NLL") == 3`},
		{"lower(text)", "Converts text to lowercase.", `lower("NLL") == "nll"`},
		{"map(list, expression)", "Transforms each item and returns the resulting list.", `map(["NLL"], lower(#)) == ["nll"]`},
		{"none(list, predicate)", "Checks whether zero items match.", `none(["safe"], # == "spam")`},
		{"one(list, predicate)", "Checks whether exactly one item matches.", `one(["spam", "safe"], # == "spam")`},
		{"trim(text[, cutset])", "Removes surrounding whitespace or the supplied set of characters.", `trim(" NLL ") == "NLL"`},
		{"upper(text)", "Converts text to uppercase.", `upper("nll") == "NLL"`},
	}
}
