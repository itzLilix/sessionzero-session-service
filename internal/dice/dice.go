// Package dice reads dice formulas such as 2d20kh1+1d6-1 and rolls them.
//
// Formulas are written with a "d" here whatever the user's language is: clients
// translate the letter, so that a roll reads the same for everyone.
package dice

import (
	"cmp"
	"crypto/rand"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/itzLilix/sessionzero-shared/validation"
)

// The frontend checks the same limits in dice.ts.
const (
	maxDice     = 100 // in the whole formula
	maxTerms    = 20
	minSides    = 2
	maxSides    = 1000
	maxConstant = 100_000

	percentile = 100
)

type keep int

const (
	keepAll keep = iota
	keepHighest
	keepLowest
)

type term struct {
	negative bool
	sides    int // 0 for a constant
	count    int // of dice, or the constant itself
	keep     keep
	kept     int
}

// Formula is a formula that can be rolled.
type Formula []term

var (
	formulaRe = regexp.MustCompile(`^\s*[+-]?\s*[^\s+-]+(\s*[+-]\s*[^\s+-]+)*\s*$`)
	splitRe   = regexp.MustCompile(`([+-]?)\s*([^\s+-]+)`)
	termRe    = regexp.MustCompile(`^(?:(\d{1,9})|(\d{0,9})d(\d{1,9}|%)(?:k([hl])(\d{0,9}))?)$`)
)

func problem(code string, params ...validation.Params) error {
	var fields validation.Fields
	fields.Add("formula", code, params...)
	return fields
}

// Parse reads a formula. Its errors are validation.Fields.
func Parse(text string) (Formula, error) {
	// Longer than any allowed formula, so not worth looking into.
	if len(text) > 1000 {
		return nil, problem(validation.InvalidFormat)
	}
	text = strings.ToLower(text)
	if strings.TrimSpace(text) == "" {
		return nil, problem(validation.Required)
	}
	if !formulaRe.MatchString(text) {
		return nil, problem(validation.InvalidFormat)
	}

	var f Formula
	dice := 0
	for _, part := range splitRe.FindAllStringSubmatch(text, -1) {
		m := termRe.FindStringSubmatch(part[2])
		if m == nil {
			return nil, problem(validation.InvalidFormat)
		}
		t := term{negative: part[1] == "-"}
		if m[1] != "" {
			t.count = number(m[1], 0)
			if t.count > maxConstant {
				return nil, problem(ConstantTooBig, validation.Params{"max": maxConstant})
			}
			f = append(f, t)
			continue
		}

		t.count = number(m[2], 1)
		if m[3] == "%" {
			t.sides = percentile
		} else {
			t.sides = number(m[3], 0)
		}
		if t.count == 0 {
			return nil, problem(NoDice)
		}
		if t.sides < minSides || t.sides > maxSides {
			return nil, problem(BadSides, validation.Params{"min": minSides, "max": maxSides})
		}
		if m[4] != "" {
			t.keep, t.kept = keepHighest, number(m[5], 1)
			if m[4] == "l" {
				t.keep = keepLowest
			}
			if t.kept < 1 || t.kept > t.count {
				return nil, problem(BadKeep)
			}
		}
		dice += t.count
		f = append(f, t)
	}

	switch {
	case dice == 0:
		return nil, problem(NoDice)
	case dice > maxDice:
		return nil, problem(TooManyDice, validation.Params{"max": maxDice})
	case len(f) > maxTerms:
		return nil, problem(TooManyTerms, validation.Params{"max": maxTerms})
	}
	return f, nil
}

// Codes of the problems only a formula has.
const (
	NoDice         = "no_dice"
	TooManyDice    = "too_many_dice"
	TooManyTerms   = "too_many_terms"
	BadSides       = "bad_sides"
	BadKeep        = "bad_keep"
	ConstantTooBig = "constant_too_big"
)

func number(digits string, missing int) int {
	if digits == "" {
		return missing
	}
	n, _ := strconv.Atoi(digits) // the expressions let only short numbers through
	return n
}

func (f Formula) String() string {
	var b strings.Builder
	for i, t := range f {
		if t.negative {
			b.WriteByte('-')
		} else if i > 0 {
			b.WriteByte('+')
		}
		if t.sides == 0 || t.count > 1 {
			b.WriteString(strconv.Itoa(t.count))
		}
		if t.sides == 0 {
			continue
		}
		b.WriteString("d" + strconv.Itoa(t.sides))
		switch t.keep {
		case keepHighest:
			b.WriteString("kh" + strconv.Itoa(t.kept))
		case keepLowest:
			b.WriteString("kl" + strconv.Itoa(t.kept))
		}
	}
	return b.String()
}

// Roll rolls the dice.
func (f Formula) Roll() *dtos.Roll {
	return f.roll(func(sides int) int {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(sides)))
		if err != nil {
			panic(err) // the system has no randomness to give
		}
		return int(n.Int64()) + 1
	})
}

func (f Formula) roll(die func(sides int) int) *dtos.Roll {
	out := &dtos.Roll{RollSummary: dtos.RollSummary{Formula: f.String()}}
	for _, t := range f {
		rolled := dtos.RollTerm{Negative: t.negative, Sides: t.sides}
		sum := t.count
		if t.sides == 0 {
			rolled.Constant = t.count
		} else {
			rolled.Dice = make([]dtos.RolledDie, t.count)
			for i := range rolled.Dice {
				rolled.Dice[i].Value = die(t.sides)
			}
			t.drop(rolled.Dice)
			sum = 0
			for _, d := range rolled.Dice {
				if !d.Dropped {
					sum += d.Value
				}
			}
		}
		if t.negative {
			sum = -sum
		}
		out.Total += sum
		out.Terms = append(out.Terms, rolled)
	}
	return out
}

// drop marks the dice that don't count. They stay in the order they fell.
func (t term) drop(rolled []dtos.RolledDie) {
	if t.keep == keepAll {
		return
	}
	order := make([]int, len(rolled))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		if t.keep == keepHighest {
			a, b = b, a
		}
		return cmp.Compare(rolled[a].Value, rolled[b].Value)
	})
	for _, i := range order[t.kept:] {
		rolled[i].Dropped = true
	}
}
