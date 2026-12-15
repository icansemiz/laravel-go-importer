package transform

import (
	"strconv"
	"strings"

	"go.laravel.com/numeric"

	"github.com/icansemiz/laravel-go-importer/reader"
)

// Decimal parses exact decimal values. The separator applies to text fields.
// Numeric tokens always use a decimal point. Grouping separators are unsupported.
// Unsupported separators return a nil converter so profile binding fails early.
func Decimal(separator rune) Converter[numeric.Decimal] {
	if separator != '.' && separator != ',' {
		return nil
	}
	return func(v reader.Value) (numeric.Decimal, error) {
		if v.Kind != reader.Text && v.Kind != reader.Number {
			return numeric.Decimal{}, errInvalid
		}
		s := strings.TrimSpace(v.Raw)
		if v.Kind == reader.Text && separator == ',' {
			if strings.Contains(s, ".") {
				return numeric.Decimal{}, errInvalid
			}
			s = strings.Replace(s, ",", ".", 1)
		}
		d, err := numeric.Parse(s)
		if err != nil {
			return numeric.Decimal{}, errInvalid
		}
		return d, nil
	}
}

// MinorUnits converts an exact amount to an int64 with the requested scale.
// It rejects excess precision and overflow. A scale outside 0..18 or an
// unsupported separator returns a nil converter.
func MinorUnits(separator rune, scale int) Converter[int64] {
	parse := Decimal(separator)
	if parse == nil || scale < 0 || scale > 18 {
		return nil
	}
	return func(v reader.Value) (int64, error) {
		amount, err := parse(v)
		if err != nil || amount.Scale() > scale {
			return 0, errInvalid
		}
		// With the scale checked, Round only pads fractional zeros.
		digits := strings.Replace(amount.Round(scale).String(), ".", "", 1)
		n, err := strconv.ParseInt(digits, 10, 64)
		if err != nil {
			return 0, errInvalid
		}
		return n, nil
	}
}
