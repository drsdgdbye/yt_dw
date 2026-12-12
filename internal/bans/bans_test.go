package bans

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestNewMissingFile(t *testing.T) {
	b, err := New(filepath.Join(t.TempDir(), "bans.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Users()) != 0 || len(b.Chats()) != 0 {
		t.Fatal("expected empty ban list")
	}
}

func TestBanUnbanAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bans.json")
	b, err := New(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := b.BanUser(20); err != nil {
		t.Fatal(err)
	}
	if err := b.BanUser(10); err != nil {
		t.Fatal(err)
	}
	if err := b.BanChat(-1002); err != nil {
		t.Fatal(err)
	}
	if err := b.BanChat(-1001); err != nil {
		t.Fatal(err)
	}

	if !b.IsUserBanned(10) || !b.IsChatBanned(-1001) {
		t.Fatal("expected IDs to be banned")
	}
	if got := b.Users(); len(got) != 2 || got[0] != 10 || got[1] != 20 {
		t.Errorf("users = %v", got)
	}
	if got := b.Chats(); len(got) != 2 || got[0] != -1002 || got[1] != -1001 {
		t.Errorf("chats = %v", got)
	}

	loaded, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.IsUserBanned(20) || !loaded.IsChatBanned(-1002) {
		t.Fatal("expected persisted bans")
	}

	if err := loaded.UnbanUser(10); err != nil {
		t.Fatal(err)
	}
	if err := loaded.UnbanChat(-1001); err != nil {
		t.Fatal(err)
	}
	if loaded.IsUserBanned(10) || loaded.IsChatBanned(-1001) {
		t.Fatal("expected IDs to be unbanned")
	}
}

func TestBanOperationsAreIdempotent(t *testing.T) {
	b, err := New(filepath.Join(t.TempDir(), "bans.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.UnbanUser(1); err != nil {
		t.Fatal(err)
	}
	if err := b.UnbanChat(-1); err != nil {
		t.Fatal(err)
	}
	if err := b.BanUser(1); err != nil {
		t.Fatal(err)
	}
	if err := b.BanUser(1); err != nil {
		t.Fatal(err)
	}
	if len(b.Users()) != 1 {
		t.Fatalf("users = %v", b.Users())
	}
}

func TestNewCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bans.json")
	if err := os.WriteFile(path, []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(path); err == nil {
		t.Fatal("expected corrupt JSON error")
	}
}

func TestSavedJSONIsSorted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bans.json")
	b, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.BanUser(2); err != nil {
		t.Fatal(err)
	}
	if err := b.BanUser(1); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored fileData
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Users) != 2 || stored.Users[0] != 1 || stored.Users[1] != 2 {
		t.Errorf("stored users = %v", stored.Users)
	}
}

func TestSaveFailureRollsBackBan(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "blocked", "bans.json")
	b, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blocked"), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.BanUser(42); err == nil {
		t.Fatal("expected save error")
	}
	if b.IsUserBanned(42) {
		t.Fatal("failed ban remained active in memory")
	}
}

func TestSaveFailureRollsBackUnban(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bans.json")
	b, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.BanChat(-42); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	if err := b.UnbanChat(-42); err == nil || !b.IsChatBanned(-42) {
		t.Fatalf("failed unban must preserve the ban: %v", err)
	}
	loaded, err := New(path)
	if err != nil || !loaded.IsChatBanned(-42) {
		t.Fatalf("failed unban must preserve the saved ban: %v", err)
	}
}

func TestRejectInvalidBanFile(t *testing.T) {
	for _, data := range []string{
		`null`, `{}`, `{"users":[]}`, `{"users":null,"chats":[]}`,
		`{"users":[],"chats":[],"chat":[]}`, `{"users":[-1],"chats":[]}`,
		`{"users":[],"chats":[0]}`, `{"users":[],"chats":[]} {}`,
	} {
		t.Run(data, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bans.json")
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := New(path); err == nil {
				t.Fatal("accepted invalid ban file")
			}
		})
	}
}

func TestConcurrentChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bans.json")
	b, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for id := int64(1); id <= 20; id++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := b.BanUser(id); err != nil {
				t.Error(err)
			}
			if err := b.BanChat(-id); err != nil {
				t.Error(err)
			}
			_ = b.IsUserBanned(id)
			_ = b.IsChatBanned(-id)
			_ = b.Users()
			_ = b.Chats()
		}()
	}
	wg.Wait()
	loaded, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Users()) != 20 || len(loaded.Chats()) != 20 {
		t.Fatal("concurrent updates were lost")
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temporary file remains: %v", err)
	}
}
