package mentions

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	annaID = "0b0e7f6a-3c1f-4a51-9d57-0c8f5b1f4a01"
	dotID  = "0b0e7f6a-3c1f-4a51-9d57-0c8f5b1f4a02"
)

func TestEncode(t *testing.T) {
	ids := map[string]string{"anna": annaID, "dot.": dotID}
	anna, dot := "<@"+annaID+">", "<@"+dotID+">"
	for text, want := range map[string]string{
		"@anna":                     anna,
		"привет, @Anna!":            "привет, " + anna + "!",
		"спроси @anna.":             "спроси " + anna + ".",
		"@anna... (@anna)":          anna + "... (" + anna + ")",
		"@anna,@anna":               anna + "," + anna,
		"@dot. и @dot":              dot + " и @dot",
		"@all @ALL. @alliance":      "<@all> <@all>. @alliance",
		"@nobody":                   "@nobody",
		"mail@anna почта@anna":      "mail@anna почта@anna",
		"https://t.me/@anna @@anna": "https://t.me/@anna @@anna",
		"@anna-мастер":              anna + "-мастер",
		"@ @- @.":                   "@ @- @.",
		anna:                        anna,
		"":                          "",
	} {
		assert.Equal(t, want, Encode(text, ids), text)
	}
}

func TestUsernames(t *testing.T) {
	assert.Equal(t, []string{"anna.", "anna", "boris"}, Usernames("@Anna. @anna @boris @all <@"+annaID+"> a@b"))
	assert.Empty(t, Usernames("nobody"))
	assert.Len(t, Usernames("@a"+strings.Repeat(".", 500)), maxName-minName+1)

	var many strings.Builder
	for i := range 2 * maxLookups {
		fmt.Fprintf(&many, "@user%d ", i)
	}
	assert.Len(t, Usernames(many.String()), maxLookups)
}

func TestUserIDs(t *testing.T) {
	assert.Equal(t, []string{annaID, dotID}, UserIDs("<@"+annaID+"> <@all> <@"+dotID+"> <@"+annaID+"> <@me>"))
}

func TestPlain(t *testing.T) {
	names := map[string]string{annaID: "anna"}
	assert.Equal(t, "@anna, @all, @…", Plain("<@"+annaID+">, <@all>, <@"+dotID+">", names))
	assert.Equal(t, "hi ", Plain("hi <@"+annaID[:20], names), "cut short")
	assert.Equal(t, "a <b> @x", Plain("a <b> @x", names))
}
