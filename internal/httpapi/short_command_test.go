package httpapi

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestShortCommandExpiryAndReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const origin = "https://astral.example"
		var store shortCommandStore
		end := time.Now().Add(15 * time.Minute)
		newEntry := func() *shortCommandEntry {
			return &shortCommandEntry{id: "pair", origin: origin, expires: time.Now().Add(10 * time.Minute), shell: "test", powershell: "test"}
		}
		first := store.issue(newEntry(), end)
		time.Sleep(time.Minute)
		entry := newEntry()
		code := store.issue(entry, end)
		if _, script := store.claim(first, origin, false); script != "" {
			t.Fatal("superseded code still available")
		}
		time.Sleep(9 * time.Minute)
		synctest.Wait()
		if store.state("pair") != "waiting" {
			t.Fatal("old timer invalidated replacement")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if store.state("pair") != "expired" || entry.shell != "" || entry.powershell != "" {
			t.Fatal("expired short command retained scripts")
		}
		if _, script := store.claim(code, origin, true); script != "" {
			t.Fatal("expired code returned a command")
		}
		time.Sleep(4 * time.Minute)
		synctest.Wait()
		if store.state("pair") != "" {
			t.Fatal("retained status past enrollment lifetime")
		}
	})
}
