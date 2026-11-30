package gatekeep

import (
	"errors"
	"math/big"
	"regexp"
	"strings"
	"time"
)

var errInvalidDuration = errors.New("invalid duration (try 30d, 1w2d, or 720h)")

// Long suffixes come before their one-letter prefixes so a token such as
// 30ms is consumed as a unit when it appears alongside days or weeks.
var durationComponent = regexp.MustCompile(`([0-9]+(?:\.[0-9]*)?|\.[0-9]+)(ns|us|µs|μs|ms|s|m|h|d|w)`)

func parseRuleDuration(text string) (time.Duration, error) {
	if strings.ContainsAny(text, "dw") {
		var err error
		text, err = normalizeExtendedDuration(text)
		if err != nil {
			return 0, err
		}
	}
	value, err := time.ParseDuration(text)
	if err != nil {
		return 0, errInvalidDuration
	}
	return value, nil
}

func normalizeExtendedDuration(text string) (string, error) {
	if len(text) > MaxExpressionBytes {
		return "", errInvalidDuration
	}
	var normalized strings.Builder
	if text[0] == '-' || text[0] == '+' {
		normalized.WriteByte(text[0])
		text = text[1:]
	}

	end := 0
	for _, match := range durationComponent.FindAllStringSubmatchIndex(text, -1) {
		if match[0] != end {
			return "", errInvalidDuration
		}
		end = match[1]
		unit := text[match[4]:match[5]]
		if unit != "d" && unit != "w" {
			normalized.WriteString(text[match[0]:end])
			continue
		}
		quantity, ok := new(big.Rat).SetString(text[match[2]:match[3]])
		if !ok {
			return "", errInvalidDuration
		}
		scale := 24 * time.Hour
		if unit == "w" {
			scale *= 7
		}
		// Convert exactly before truncating to nanoseconds, as each Go
		// duration component contributes an integral nanosecond count.
		nanos := new(big.Int).Mul(quantity.Num(), big.NewInt(int64(scale)))
		nanos.Quo(nanos, quantity.Denom())
		if !nanos.IsUint64() {
			return "", errInvalidDuration
		}
		normalized.WriteString(nanos.String())
		normalized.WriteString("ns")
	}
	if end != len(text) {
		return "", errInvalidDuration
	}
	// Let the standard parser enforce the range on the complete sum,
	// including the asymmetric bound for negative durations.
	return normalized.String(), nil
}
