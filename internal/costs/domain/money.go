package domain

import (
	"strconv"
	"strings"
)

// Micros is an amount in millionths of a euro.
type Micros int64

// ParseEuros reads a decimal number of euros with at most 6 decimals.
func ParseEuros(s string) (Micros, error) {
	whole, frac, dotted := strings.Cut(s, ".")
	if !digitsOnly(whole) || (dotted && !digitsOnly(frac)) || len(frac) > 6 {
		return 0, &InvalidAmountError{}
	}
	n, err := strconv.ParseInt(whole+frac+strings.Repeat("0", 6-len(frac)), 10, 64)
	if err != nil {
		return 0, &InvalidAmountError{} // ponytail: only overflow reaches here, digits are checked above
	}
	return Micros(n), nil
}

func digitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
