package store

import (
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlayerPersistenceAndKeys(t *testing.T) {
	dir := t.TempDir()
	p, err := NewPlayers(dir)
	require.NoError(t, err)
	token := NewDevice()
	ref := Device(token)
	require.ErrorIs(t, p.Resume(token), ErrPlayerAuth)
	first, err := p.Profile(ref)
	require.NoError(t, err)
	require.Nil(t, first.WinRate)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
	for _, won := range []bool{false, true, true} {
		require.NoError(t, p.Record(ref, won, false))
	}
	require.NoError(t, p.Record(ref, true, true))
	old, err := p.IssueRecovery(ref)
	require.NoError(t, err)
	code, err := p.IssueRecovery(ref)
	require.NoError(t, err)
	reader, err := p.SetReader(ref, true)
	require.NoError(t, err)
	p, err = NewPlayers(dir)
	require.NoError(t, err)
	require.NoError(t, p.Resume(token))
	require.ErrorIs(t, p.Resume(reader), ErrPlayerAuth)
	require.ErrorIs(t, p.Resume(code), ErrPlayerAuth)
	for _, bad := range []string{token, reader, old, "", strings.Repeat("../", 200)} {
		_, _, err = p.Restore(bad)
		require.ErrorIs(t, err, ErrPlayerAuth)
	}
	for _, bad := range []string{token, code, old, "", strings.Replace(code, recoveryPrefix, readerPrefix, 1)} {
		_, err = p.Read(bad)
		require.ErrorIs(t, err, ErrPlayerAuth)
	}
	other, replacement, err := p.Restore(code)
	require.NoError(t, err)
	require.NotEqual(t, code, replacement)
	require.NotEqual(t, token, other)
	require.NoError(t, p.Resume(token))
	require.NoError(t, p.Resume(other))
	_, _, err = p.Restore(code)
	require.ErrorIs(t, err, ErrPlayerAuth)
	view, err := p.Profile(Device(other))
	require.NoError(t, err)
	require.True(t, view.HasRecovery)
	require.True(t, view.HasStatsKey)
	require.Equal(t, 2, view.Wins)
	require.Equal(t, 1, view.Losses)
	require.Equal(t, 1, view.Substituted)
	require.Equal(t, 3, view.Games)
	require.Equal(t, 66.7, *view.WinRate)
	seen, err := p.Read(reader)
	require.NoError(t, err)
	require.Equal(t, view.Stats, seen)
	raw, err := os.ReadFile(p.path(ref))
	require.NoError(t, err)
	for _, credential := range []string{token, code, other, replacement, reader} {
		require.NotContains(t, string(raw), credential)
	}
	info, err := os.Stat(p.path(ref))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	key, err := p.SetReader(Device(other), true)
	require.NoError(t, err)
	_, err = p.Read(reader)
	require.ErrorIs(t, err, ErrPlayerAuth)
	_, err = p.SetReader(ref, false)
	require.NoError(t, err)
	_, err = p.Read(key)
	require.ErrorIs(t, err, ErrPlayerAuth)
}

func TestConcurrentPlayerResults(t *testing.T) {
	p, err := NewPlayers(t.TempDir())
	require.NoError(t, err)
	ref := Device(NewDevice())
	code, err := p.IssueRecovery(ref)
	require.NoError(t, err)
	var group sync.WaitGroup
	success := make(chan bool, 20)
	for i := range 20 {
		group.Go(func() {
			if err := p.Record(ref, i%2 == 0, false); err != nil {
				t.Error(err)
			}
			if _, _, err := p.Restore(code); err == nil {
				success <- true
			}
		})
	}
	group.Wait()
	require.Len(t, success, 1)
	out, err := p.Profile(ref)
	require.NoError(t, err)
	require.Equal(t, 20, out.Games)
	require.Equal(t, 10, out.Wins)
}

func TestPlayerRefusesDamagedFileAndUnknownDevice(t *testing.T) {
	p, err := NewPlayers(t.TempDir())
	require.NoError(t, err)
	ref := Device(NewDevice())
	require.NoError(t, p.Record(ref, true, false))
	unverified := newCredential(devicePrefix, ref.id)
	require.ErrorIs(t, p.Resume(unverified), ErrPlayerAuth)
	_, err = p.IssueRecovery(Device(unverified))
	require.ErrorIs(t, err, ErrPlayerAuth)
	require.NoError(t, os.WriteFile(p.path(ref), []byte("{"), 0600))
	require.Error(t, p.Record(ref, false, false))
	raw, err := os.ReadFile(p.path(ref))
	require.NoError(t, err)
	require.Equal(t, "{", string(raw))
}
