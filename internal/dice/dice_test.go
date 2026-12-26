package dice

import (
	"strings"
	"testing"

	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/itzLilix/sessionzero-shared/validation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	for text, want := range map[string]string{
		"1d6+3d4+1":                     "d6+3d4+1",
		" D20 - 2 ":                     "d20-2",
		"-d4+10":                        "-d4+10",
		"+d4":                           "d4",
		"d%":                            "d100",
		"2d20kh":                        "2d20kh1",
		"2d20kl1+4d6kh3":                "2d20kl1+4d6kh3",
		"100d1000":                      "100d1000",
		"1+1+d6":                        "1+1+d6",
		"d6" + strings.Repeat("+1", 19): "d6" + strings.Repeat("+1", 19),
	} {
		f, err := Parse(text)
		if assert.NoError(t, err, text) {
			assert.Equal(t, want, f.String(), text)
		}
	}
}

func TestParse_Rejects(t *testing.T) {
	for text, code := range map[string]string{
		"":                              validation.Required,
		"  ":                            validation.Required,
		"abc":                           validation.InvalidFormat,
		"d":                             validation.InvalidFormat,
		"2к6":                           validation.InvalidFormat,
		"d6+":                           validation.InvalidFormat,
		"d6++1":                         validation.InvalidFormat,
		"d6 d6":                         validation.InvalidFormat,
		"2 d6":                          validation.InvalidFormat,
		"d6kh1kl1":                      validation.InvalidFormat,
		"d6.5":                          validation.InvalidFormat,
		"d9999999999":                   validation.InvalidFormat,
		strings.Repeat("+1", 600):       validation.InvalidFormat,
		"5+3":                           NoDice,
		"0d6":                           NoDice,
		"d1":                            BadSides,
		"d0":                            BadSides,
		"d1001":                         BadSides,
		"2d6kh3":                        BadKeep,
		"2d6kh0":                        BadKeep,
		"101d6":                         TooManyDice,
		"60d6+41d4":                     TooManyDice,
		"d6+100001":                     ConstantTooBig,
		"d6" + strings.Repeat("+1", 20): TooManyTerms,
	} {
		_, err := Parse(text)
		var fields validation.Fields
		if assert.ErrorAs(t, err, &fields, text) {
			assert.Equal(t, code, fields[0].Code, text)
			assert.Equal(t, "formula", fields[0].Field)
		}
	}
}

func TestRoll(t *testing.T) {
	falls := func(values ...int) func(int) int {
		return func(int) int {
			v := values[0]
			values = values[1:]
			return v
		}
	}
	f, err := Parse("4d6kh3-2d20kl1+2")
	require.NoError(t, err)
	assert.Equal(t, &dtos.Roll{
		RollSummary: dtos.RollSummary{Formula: "4d6kh3-2d20kl1+2", Total: 5 + 2 + 6 - 7 + 2},
		Terms: []dtos.RollTerm{
			{Sides: 6, Dice: []dtos.RolledDie{{Value: 5}, {Value: 2}, {Value: 2, Dropped: true}, {Value: 6}}},
			{Sides: 20, Negative: true, Dice: []dtos.RolledDie{{Value: 7}, {Value: 19, Dropped: true}}},
			{Constant: 2},
		},
	}, f.roll(falls(5, 2, 2, 6, 7, 19)))
}

func TestRoll_CoversAllSides(t *testing.T) {
	f, err := Parse("100d6")
	require.NoError(t, err)
	seen := map[int]bool{}
	for range 20 {
		for _, d := range f.Roll().Terms[0].Dice {
			seen[d.Value] = true
		}
	}
	assert.Equal(t, map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true, 6: true}, seen)
}
