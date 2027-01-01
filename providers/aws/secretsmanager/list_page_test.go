package secretsmanager

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedList(t *testing.T, m *Mock, names ...string) {
	t.Helper()

	for _, n := range names {
		_, err := m.CreateSecret(context.Background(), driver.SecretConfig{
			Name: n, Description: "desc " + n, Tags: map[string]string{"env": "prod", "k-" + n: "v"},
		}, []byte("x"))
		require.NoError(t, err)
	}
}

func listNames(res *driver.ListSecretsResult) []string {
	out := make([]string, 0, len(res.Secrets))
	for i := range res.Secrets {
		out = append(out, res.Secrets[i].Name)
	}

	return out
}

func TestListSecretsPageFilters(t *testing.T) {
	m := newTestMock()
	seedList(t, m, "alpha", "beta", "alphabet")

	tests := []struct {
		name    string
		filters []driver.ListSecretFilter
		want    []string
	}{
		{"name prefix", []driver.ListSecretFilter{{Key: "name", Values: []string{"alpha"}}}, []string{"alpha", "alphabet"}},
		{"name negation", []driver.ListSecretFilter{{Key: "name", Values: []string{"!alpha"}}}, []string{"beta"}},
		{"tag-key", []driver.ListSecretFilter{{Key: "tag-key", Values: []string{"k-beta"}}}, []string{"beta"}},
		{"description case-insensitive", []driver.ListSecretFilter{{Key: "description", Values: []string{"DESC AL"}}},
			[]string{"alpha", "alphabet"}},
		{"all words", []driver.ListSecretFilter{{Key: "all", Values: []string{"PROD bet"}}}, []string{"alphabet", "beta"}},
		{"AND across filters", []driver.ListSecretFilter{
			{Key: "name", Values: []string{"alpha"}}, {Key: "tag-key", Values: []string{"k-alphabet"}},
		}, []string{"alphabet"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := m.ListSecretsPage(context.Background(), &driver.ListSecretsOptions{Filters: tt.filters})
			require.NoError(t, err)
			assert.Equal(t, tt.want, listNames(res))
		})
	}
}

func TestListSecretsPageValidation(t *testing.T) {
	m := newTestMock()
	zero, big := int32(0), int32(101)

	for name, opts := range map[string]*driver.ListSecretsOptions{
		"filter key": {Filters: []driver.ListSecretFilter{{Key: "Name"}}},
		"sort by":    {SortBy: "bogus"},
		"sort order": {SortOrder: "up"},
		"max low":    {MaxResults: &zero},
		"max high":   {MaxResults: &big},
	} {
		_, err := m.ListSecretsPage(context.Background(), opts)
		assert.True(t, errors.Is(err, driver.ErrInvalidListInput), name)
	}

	_, err := m.ListSecretsPage(context.Background(), &driver.ListSecretsOptions{NextToken: "!!"})
	assert.True(t, errors.Is(err, driver.ErrInvalidNextToken))
}

func TestListSecretsPageSortTiesFallBackToNameAcrossPages(t *testing.T) {
	m, _ := newClockedMock()
	// Same clock instant: every created-date ties, so name breaks the tie.
	seedList(t, m, "c", "a", "d", "b")

	two := int32(2)
	opts := &driver.ListSecretsOptions{SortBy: "created-date", MaxResults: &two}

	var got []string

	for {
		res, err := m.ListSecretsPage(context.Background(), opts)
		require.NoError(t, err)

		got = append(got, listNames(res)...)

		if res.NextToken == "" {
			break
		}

		opts.NextToken = res.NextToken
	}

	assert.Equal(t, []string{"a", "b", "c", "d"}, got)
}

func TestListSecretsPageResumesAfterDeleteBetweenPages(t *testing.T) {
	m, fc := newClockedMock()
	ctx := context.Background()

	for _, n := range []string{"s1", "s2", "s3", "s4", "s5"} {
		seedList(t, m, n)
		fc.Advance(time.Minute)
	}

	two := int32(2)
	first, err := m.ListSecretsPage(ctx, &driver.ListSecretsOptions{SortBy: "created-date", MaxResults: &two})
	require.NoError(t, err)
	assert.Equal(t, []string{"s1", "s2"}, listNames(first))

	// Delete the last-returned secret and an upcoming one between pages.
	for _, n := range []string{"s2", "s3"} {
		_, _, err = m.DeleteSecretWithOptions(ctx, n, nil, true)
		require.NoError(t, err)
	}

	second, err := m.ListSecretsPage(ctx, &driver.ListSecretsOptions{
		SortBy: "created-date", MaxResults: &two, NextToken: first.NextToken,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"s4", "s5"}, listNames(second))
	assert.Empty(t, second.NextToken)
}

func TestLastChangedDateAdvancesOnEveryMutation(t *testing.T) {
	ctx := context.Background()

	mutations := map[string]func(m *Mock) error{
		"TagSecret":   func(m *Mock) error { return m.TagSecret(ctx, "s", map[string]string{"a": "b"}) },
		"UntagSecret": func(m *Mock) error { return m.UntagSecret(ctx, "s", []string{"env"}) },
		"PutResourcePolicy": func(m *Mock) error {
			_, err := m.PutResourcePolicy(ctx, "s", `{"Version":"2012-10-17"}`)
			return err
		},
		"DeleteResourcePolicy": func(m *Mock) error { _, err := m.DeleteResourcePolicy(ctx, "s"); return err },
		"DeleteSecret":         func(m *Mock) error { _, _, err := m.DeleteSecretWithOptions(ctx, "s", nil, false); return err },
		"RestoreSecret": func(m *Mock) error {
			if _, _, err := m.DeleteSecretWithOptions(ctx, "s", nil, false); err != nil {
				return err
			}
			_, err := m.RestoreSecret(ctx, "s")
			return err
		},
		"CancelRotateSecret": func(m *Mock) error { _, _, err := m.CancelRotateSecret(ctx, "s"); return err },
	}

	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			m, fc := newClockedMock()
			seedList(t, m, "s")

			before, err := m.GetSecret(ctx, "s")
			require.NoError(t, err)

			fc.Advance(time.Hour)
			require.NoError(t, mutate(m))

			after, err := m.SecretMetadata(ctx, "s")
			require.NoError(t, err)
			assert.NotEqual(t, before.UpdatedAt, after.UpdatedAt)
			assert.Equal(t, fc.Now().UTC().Format(time.RFC3339), after.UpdatedAt)
		})
	}
}
