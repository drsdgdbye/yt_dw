package bans

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

var (
	ErrCreateDir  = errors.New("create bans dir")
	ErrCreateFile = errors.New("create bans file")
	ErrEncode     = errors.New("encode bans")
	ErrClose      = errors.New("close bans file")
	ErrRename     = errors.New("rename bans file")
)

type fileData struct {
	Users []int64 `json:"users"`
	Chats []int64 `json:"chats"`
}

// BanList хранит списки заблокированных пользователей и чатов.
type BanList struct {
	mu       sync.RWMutex
	savePath string
	users    map[int64]struct{}
	chats    map[int64]struct{}
}

// New создаёт BanList и загружает существующие блокировки.
// Отсутствующий файл считается пустым списком.
func New(savePath string) (*BanList, error) {
	b := &BanList{
		savePath: savePath,
		users:    make(map[int64]struct{}),
		chats:    make(map[int64]struct{}),
	}

	data, err := os.ReadFile(savePath)
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, fmt.Errorf("чтение списка блокировок: %w", err)
	}

	var stored fileData
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("разбор списка блокировок: %w", err)
	}
	for _, id := range stored.Users {
		b.users[id] = struct{}{}
	}
	for _, id := range stored.Chats {
		b.chats[id] = struct{}{}
	}

	return b, nil
}

// IsUserBanned проверяет блокировку пользователя.
func (b *BanList) IsUserBanned(userID int64) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	_, ok := b.users[userID]
	return ok
}

// IsChatBanned проверяет блокировку чата.
func (b *BanList) IsChatBanned(chatID int64) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	_, ok := b.chats[chatID]
	return ok
}

// BanUser добавляет пользователя в список блокировок.
func (b *BanList) BanUser(userID int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.users[userID] = struct{}{}
	return b.save()
}

// UnbanUser удаляет пользователя из списка блокировок.
func (b *BanList) UnbanUser(userID int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.users, userID)
	return b.save()
}

// BanChat добавляет чат в список блокировок.
func (b *BanList) BanChat(chatID int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.chats[chatID] = struct{}{}
	return b.save()
}

// UnbanChat удаляет чат из списка блокировок.
func (b *BanList) UnbanChat(chatID int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.chats, chatID)
	return b.save()
}

// Users возвращает отсортированный список заблокированных пользователей.
func (b *BanList) Users() []int64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return sortedIDs(b.users)
}

// Chats возвращает отсортированный список заблокированных чатов.
func (b *BanList) Chats() []int64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return sortedIDs(b.chats)
}

func sortedIDs(ids map[int64]struct{}) []int64 {
	result := make([]int64, 0, len(ids))
	for id := range ids {
		result = append(result, id)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

func (b *BanList) save() error {
	users := sortedIDs(b.users)
	chats := sortedIDs(b.chats)

	dir := filepath.Dir(b.savePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("%w: %w", ErrCreateDir, err)
	}

	tmpPath := b.savePath + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCreateFile, err)
	}

	if err := json.NewEncoder(f).Encode(fileData{Users: users, Chats: chats}); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("%w: %w", ErrEncode, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("%w: %w", ErrClose, err)
	}
	if err := os.Rename(tmpPath, b.savePath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("%w: %w", ErrRename, err)
	}

	return nil
}
