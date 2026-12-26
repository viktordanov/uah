package mcp_test

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/mcp"
)

// TestFileStore_ParallelLogins: several uahs, each with its own store on
// one file, log in, log out and refresh a login at once, and no login or
// logout is undone.
func TestFileStore_ParallelLogins(t *testing.T) {
	t.Parallel()
	const uahs = 24
	file := filepath.Join(t.TempDir(), "credentials.json")
	creds := func(kind string, i int) mcp.Credentials {
		return mcp.Credentials{ServerName: fmt.Sprintf("%s-%d", kind, i), ServerURL: "https://example.test/mcp", AccessToken: "token"}
	}
	for i := range uahs {
		require.NoError(t, (&mcp.FileStore{Path: file}).Save(creds("old", i)))
	}

	var wg sync.WaitGroup
	for i := range uahs {
		wg.Go(func() { assert.NoError(t, (&mcp.FileStore{Path: file}).Save(creds("new", i))) })
		wg.Go(func() {
			c := creds("old", i)
			gone, err := (&mcp.FileStore{Path: file}).Delete(c.ServerName, c.ServerURL)
			assert.NoError(t, err)
			assert.True(t, gone, c.ServerName)
		})
		wg.Go(func() { // a refresh of the login that another uah ends
			next := creds("old", i)
			next.AccessToken = "refreshed"
			_, err := (&mcp.FileStore{Path: file}).Replace(creds("old", i), next)
			assert.NoError(t, err)
		})
	}
	wg.Wait()

	for i := range uahs {
		c := creds("new", i)
		_, err := (&mcp.FileStore{Path: file}).Load(c.ServerName, c.ServerURL)
		require.NoError(t, err, "%s was lost", c.ServerName)
		c = creds("old", i)
		_, err = (&mcp.FileStore{Path: file}).Load(c.ServerName, c.ServerURL)
		require.ErrorIs(t, err, mcp.ErrNoCredentials, "%s came back", c.ServerName)
	}
}
