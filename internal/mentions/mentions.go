// Package mentions converts between the @username people type and the reference
// to a user that is stored in its place, which outlives a change of username.
package mentions

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/itzLilix/sessionzero-shared/dtos"
)

const (
	// everyone is what follows the @ in a mention of the whole chat. The profile
	// service doesn't let anyone take it as a username.
	everyone = "all"
	// maxLookups bounds the usernames looked up for one message.
	maxLookups = 50
	// The bounds the profile service sets for usernames.
	minName, maxName = 2, 32
	// unknown stands for a user whose name could not be found out.
	unknown = "…"
)

var (
	// The characters are those the profile service allows in usernames.
	typed  = regexp.MustCompile(`@[a-zA-Z0-9_.\-]+`)
	stored = regexp.MustCompile(`<@(all|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})>`)
	cut    = regexp.MustCompile(`<@[0-9a-z\-]*$`)
)

// Usernames lists, in lower case, everything in the text that may be a mentioned
// username. "@anna." gives both "anna." and "anna", as names may end in a dot.
func Usernames(text string) []string {
	var names []string
	for _, at := range typedAt(text) {
		for _, name := range candidates(text[at[0]+1 : at[1]]) {
			name = strings.ToLower(name)
			if len(name) < minName || len(name) > maxName {
				continue
			}
			if name != everyone && !slices.Contains(names, name) && len(names) < maxLookups {
				names = append(names, name)
			}
		}
	}
	return names
}

// Encode replaces the mentions of the users, given as ids by username in lower
// case, and of everyone. The rest stays text.
func Encode(text string, ids map[string]string) string {
	var out strings.Builder
	done := 0
	for _, at := range typedAt(text) {
		for _, name := range candidates(text[at[0]+1 : at[1]]) {
			id, ok := ids[strings.ToLower(name)]
			if strings.EqualFold(name, everyone) {
				id, ok = everyone, true
			}
			if ok {
				out.WriteString(text[done:at[0]])
				out.WriteString("<@" + id + ">")
				done = at[0] + 1 + len(name)
				break
			}
		}
	}
	out.WriteString(text[done:])
	return out.String()
}

// UserIDs lists the users mentioned in a stored text.
func UserIDs(body string) []string {
	var ids []string
	for _, match := range stored.FindAllStringSubmatch(body, -1) {
		if id := match[1]; id != everyone && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// Plain turns a stored text, possibly cut short, into the one to show, given
// usernames by id.
func Plain(body string, names map[string]string) string {
	body = stored.ReplaceAllStringFunc(body, func(ref string) string {
		id := ref[2 : len(ref)-1]
		if id == everyone {
			return "@" + everyone
		}
		if name, ok := names[id]; ok {
			return "@" + name
		}
		return "@" + unknown
	})
	return cut.ReplaceAllString(body, "")
}

// Names gives the usernames by id, as Plain takes them.
func Names(users []dtos.MentionedUser) map[string]string {
	names := make(map[string]string, len(users))
	for _, u := range users {
		names[u.ID] = u.Username
	}
	return names
}

// typedAt finds the bounds of what looks like mentions. An @ inside a word, an
// email or a link is not one.
func typedAt(text string) [][]int {
	return slices.DeleteFunc(typed.FindAllStringIndex(text, -1), func(at []int) bool {
		before, size := utf8.DecodeLastRuneInString(text[:at[0]])
		return size > 0 && (unicode.IsLetter(before) || unicode.IsDigit(before) || strings.ContainsRune("_.-@/<", before))
	})
}

// candidates gives the name and what is left of it without the punctuation at
// its end, from the longest.
func candidates(name string) []string {
	names := []string{name}
	for strings.HasSuffix(name, ".") || strings.HasSuffix(name, "-") {
		name = name[:len(name)-1]
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}
