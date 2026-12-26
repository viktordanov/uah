package mcp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/config/tomledit"
)

// memKeyring is a keyring in memory that can be locked, also after some
// loads, or refuse a save.
type memKeyring struct {
	logins       map[string]Credentials
	locked, full bool
	lockAfter    int // so many loads, when positive
}

var errKeyring = errors.New("the keyring refused")

func (k *memKeyring) Load(server, url string) (Credentials, error) {
	c, ok := k.logins[storeKey(server, url)]
	locked := k.locked
	if k.lockAfter--; k.lockAfter == 0 {
		k.locked = true
	}
	switch {
	case locked:
		return Credentials{}, errKeyring
	case !ok:
		return Credentials{}, ErrNoCredentials
	}

	return c, nil
}

func (k *memKeyring) Save(c Credentials) error {
	if k.locked || k.full {
		return errKeyring
	}
	k.logins[storeKey(c.ServerName, c.ServerURL)] = c

	return nil
}

func (k *memKeyring) Replace(Credentials, Credentials) (bool, error) {
	return false, errors.New("the auto store checks for itself")
}

func (k *memKeyring) Delete(server, url string) (bool, error) {
	if k.locked {
		return false, errKeyring
	}
	_, ok := k.logins[storeKey(server, url)]
	delete(k.logins, storeKey(server, url))

	return ok, nil
}

// heldFile is a file store whose lock another uah holds during Replace.
type heldFile struct{ *FileStore }

var errHeld = errors.New("another uah is editing the file")

func (heldFile) Replace(Credentials, Credentials) (bool, error) { return false, errHeld }

// TestAutoStoreReplace: a refreshed login is kept wherever it can be, in
// the keyring or the file, and no older copy of it stays in the other.
func TestAutoStoreReplace(t *testing.T) {
	t.Parallel()
	login := func(token string) Credentials {
		return Credentials{ServerName: "docs", ServerURL: "https://example.test/mcp", AccessToken: token}
	}
	open := func(t *testing.T) (autoStore, *memKeyring, *FileStore) {
		t.Helper()
		k, f := &memKeyring{logins: map[string]Credentials{}}, &FileStore{Path: filepath.Join(t.TempDir(), "logins.json")}

		return autoStore{keyring: k, file: f}, k, f
	}
	replace := func(t *testing.T, s autoStore, want bool) {
		t.Helper()
		replaced, err := s.Replace(login("old"), login("new"))
		require.NoError(t, err)
		assert.Equal(t, want, replaced)
	}
	holds := func(t *testing.T, s CredentialStore, token string) {
		t.Helper()
		c, err := s.Load("docs", "https://example.test/mcp")
		if token == "" {
			require.ErrorIs(t, err, ErrNoCredentials)

			return
		}
		require.NoError(t, err)
		assert.Equal(t, token, c.AccessToken)
	}

	t.Run("in the file", func(t *testing.T) {
		t.Parallel()
		s, _, f := open(t)
		require.NoError(t, f.Save(login("old")))
		replace(t, s, true)
		holds(t, s, "new")
	})
	t.Run("in a file it cannot write", func(t *testing.T) {
		t.Parallel()
		if os.Getuid() == 0 {
			t.Skip("root writes to any folder")
		}
		s, k, f := open(t)
		require.NoError(t, f.Save(login("old")))
		require.NoError(t, os.Chmod(filepath.Dir(f.Path), 0o500))
		t.Cleanup(func() { _ = os.Chmod(filepath.Dir(f.Path), 0o700) })
		replace(t, s, true)
		holds(t, k, "new")
	})
	t.Run("in a keyring that refuses the new one", func(t *testing.T) {
		t.Parallel()
		s, k, f := open(t)
		require.NoError(t, k.Save(login("old")))
		k.full = true
		replace(t, s, true)
		holds(t, f, "new")
		holds(t, s, "new")
	})
	t.Run("in the keyring, with a stale copy in the file", func(t *testing.T) {
		t.Parallel()
		s, k, f := open(t)
		require.NoError(t, k.Save(login("old")))
		require.NoError(t, f.Save(login("stale")))
		replace(t, s, true)
		holds(t, k, "new")
		holds(t, f, "")
	})
	t.Run("replaced in a keyring that locks, with a stale copy in the file", func(t *testing.T) {
		t.Parallel()
		s, k, f := open(t)
		require.NoError(t, k.Save(login("another")))
		require.NoError(t, f.Save(login("old")))
		k.lockAfter = 1
		replace(t, s, false)
		k.locked = false
		holds(t, s, "another")
	})
	t.Run("in a file another edit holds, with a locked keyring", func(t *testing.T) {
		t.Parallel()
		_, k, f := open(t)
		k.locked = true
		require.NoError(t, f.Save(login("old")))
		held := heldFile{f}
		_, err := autoStore{keyring: k, file: held}.Replace(login("old"), login("new"))
		require.ErrorIs(t, err, errHeld, "never saved without the check under the lock")
		holds(t, f, "old")
	})
	t.Run("replaced or gone meanwhile", func(t *testing.T) {
		t.Parallel()
		s, k, f := open(t)
		require.NoError(t, k.Save(login("another")))
		replace(t, s, false)
		holds(t, s, "another")
		_, err := s.Delete("docs", "https://example.test/mcp")
		require.NoError(t, err)
		unlock, err := tomledit.Lock(f.Path) // nothing is stored, so it waits for no one
		require.NoError(t, err)
		defer unlock()
		replace(t, s, false)
		holds(t, s, "")
	})
}
