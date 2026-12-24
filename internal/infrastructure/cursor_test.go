package infrastructure

import (
	"testing"

	sq "github.com/Masterminds/squirrel"
	"github.com/itzLilix/sessionzero-shared/cursor"
	"github.com/itzLilix/sessionzero-shared/dtos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyCursor_SystemSort(t *testing.T) {
	name, curated := "D&D", true
	tests := []struct {
		label   string
		cur     sessionCursor
		wantErr bool
	}{
		{"complete", sessionCursor{System: &name, SystemIsCur: &curated}, false},
		{"missing curated flag", sessionCursor{System: &name}, true},
		{"missing name", sessionCursor{SystemIsCur: &curated}, true},
	}
	for _, tc := range tests {
		t.Run(tc.label, func(t *testing.T) {
			tc.cur.Sort, tc.cur.SortOrder, tc.cur.ID = dtos.SortSessionSystem, dtos.SortAsc, "id-1"

			_, err := applyCursor(sq.Select("1"), &tc.cur, dtos.SortSessionSystem, dtos.SortAsc)
			if tc.wantErr {
				assert.ErrorIs(t, err, cursor.ErrInvalidCursor)
				return
			}
			require.NoError(t, err)
		})
	}
}
