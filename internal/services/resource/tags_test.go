package resource

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/database"
	"rmbl/internal/models"
)

// numberedTags returns n distinct valid tags.
func numberedTags(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("tag-%d", i)
	}
	return out
}

func TestValidateCanonicalTags(t *testing.T) {
	tests := []struct {
		name    string
		tags    []string
		wantErr bool
		wantMsg string
		noHint  bool
	}{
		{name: "nil", tags: nil},
		{name: "empty", tags: []string{}},
		{name: "canonical", tags: []string{"db", "ci-cd"}},
		{name: "uppercase", tags: []string{"DB"}, wantErr: true, wantMsg: `use "db"`},
		{name: "too short", tags: []string{"a"}, wantErr: true},
		{name: "comma", tags: []string{"a,b"}, wantErr: true},
		{name: "space", tags: []string{"bad tag"}, wantErr: true},
		{name: "too long", tags: []string{strings.Repeat("a", 21)}, wantErr: true},
		{name: "too long uppercase", tags: []string{strings.Repeat("A", 21)}, wantErr: true, wantMsg: "2-20"},
		{name: "duplicate", tags: []string{"db", "db"}, wantErr: true, wantMsg: "duplicated"},
		{name: "empty string", tags: []string{""}, wantErr: true},
		{name: "uppercase still invalid", tags: []string{"Bad Tag"}, wantErr: true, noHint: true},
		{name: "max tags", tags: numberedTags(MaxTags)},
		{name: "one over max", tags: numberedTags(MaxTags + 1), wantErr: true, wantMsg: "at most 10 tags"},
		{name: "count checked before tags", tags: append([]string{"A"}, numberedTags(MaxTags)...), wantErr: true, wantMsg: "at most 10 tags"},
		{name: "unicode", tags: []string{"ÉÉ"}, wantErr: true, noHint: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateCanonicalTags(tt.tags)
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrInvalidTags)
			if tt.wantMsg != "" {
				assert.Contains(t, err.Error(), tt.wantMsg)
			}
			if tt.noHint {
				assert.NotContains(t, err.Error(), "use ")
			}
		})
	}
}

func TestValidateCanonicalTags_LongTagIsTruncatedInMessage(t *testing.T) {
	err := ValidateCanonicalTags([]string{strings.Repeat("x", 5000)})
	require.ErrorIs(t, err, ErrInvalidTags)
	assert.Less(t, len(err.Error()), 200)
}

func TestValidateCanonicalTags_IsAnInputError(t *testing.T) {
	err := ValidateCanonicalTags([]string{"DB"})
	assert.True(t, IsInputError(err))
}

func TestNormaliseTags(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    []string
		wantErr string
	}{
		{name: "empty", raw: "", want: nil},
		{name: "ten valid", raw: strings.Join(numberedTags(10), ","), want: numberedTags(10)},
		{name: "eleven valid", raw: strings.Join(numberedTags(11), ","), wantErr: "at most 10 tags"},
		{name: "duplicates collapse", raw: strings.Join(append(numberedTags(10), "tag-0", "TAG-1"), ","), want: numberedTags(10)},
		{name: "invalid pieces do not count", raw: strings.Join(append(numberedTags(10), "a", "bad tag", "x!", "", " ", "z"), ","), want: numberedTags(10)},
		{name: "trims and lowercases", raw: " DB , Ci-CD ", want: []string{"db", "ci-cd"}},
		{name: "oversized input", raw: strings.Repeat("a", maxTagsInputLen+1), wantErr: "longer than 220 characters"},
		{name: "input at bound", raw: strings.Repeat("a", maxTagLen) + strings.Repeat(" ", maxTagsInputLen-maxTagLen), want: []string{strings.Repeat("a", maxTagLen)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normaliseTags(tt.raw)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, ErrInvalidTags)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCreateResource_RejectsTooManyTags(t *testing.T) {
	user := createTestUser(t, "tagcap")
	t.Cleanup(func() { database.DB.Delete(&user) })
	svc := NewResourceService(database.DB)

	in := validInput("tagcap-over")
	in.Tags = strings.Join(numberedTags(MaxTags+1), ",")
	before := countRows(t)
	_, err := svc.CreateResource(in, user.ID, nil)
	require.ErrorIs(t, err, ErrInvalidTags)
	assert.True(t, IsInputError(err))
	assert.Equal(t, before, countRows(t))

	in = validInput("tagcap-dup")
	in.Tags = strings.Join(append(numberedTags(MaxTags), "tag-0", "tag-1"), ",")
	res, err := svc.CreateResource(in, user.ID, nil)
	require.NoError(t, err)
	cleanupResource(t, res)
	assert.Len(t, res.Tags, MaxTags)
	var joins int64
	require.NoError(t, database.DB.Table("resource_tags").Where("nomad_resource_id = ?", res.ID).Count(&joins).Error)
	assert.EqualValues(t, MaxTags, joins)
}

func TestUpdateResource_RejectsTooManyTags(t *testing.T) {
	e := newUpdateEnv(t, "tagcapu")
	res := e.create(t, "tagcapu-res", e.ownerA.ID, nil)
	in := updateInput(res, "personal")
	in.Tags = "keep-1,keep-2"
	_, err := e.svc.UpdateResource(res.ID, in, e.ownerA.ID)
	require.NoError(t, err)

	in.Tags = strings.Join(numberedTags(MaxTags+1), ",")
	before := countRows(t)
	_, err = e.svc.UpdateResource(res.ID, in, e.ownerA.ID)
	require.ErrorIs(t, err, ErrInvalidTags)
	assert.Equal(t, before, countRows(t))

	var got models.NomadResource
	require.NoError(t, database.DB.Preload("Tags").First(&got, res.ID).Error)
	assert.Len(t, got.Tags, 2)
}
