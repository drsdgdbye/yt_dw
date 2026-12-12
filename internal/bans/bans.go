package bans

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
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
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&stored); err != nil {
		return nil, fmt.Errorf("разбор списка блокировок: %w", err)
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF || stored.Users == nil || stored.Chats == nil {
		return nil, errors.New("ожидается один объект с массивами users и chats")
	}
	for _, id := range stored.Users {
		if id <= 0 {
			return nil, fmt.Errorf("некорректный ID пользователя: %d", id)
		}
		b.users[id] = struct{}{}
	}
	for _, id := range stored.Chats {
		if id == 0 {
			return nil, errors.New("ID чата не может быть нулём")
		}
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
	return b.change(b.users, userID, true)
}

// UnbanUser удаляет пользователя из списка блокировок.
func (b *BanList) UnbanUser(userID int64) error {
	return b.change(b.users, userID, false)
}

// BanChat добавляет чат в список блокировок.
func (b *BanList) BanChat(chatID int64) error {
	return b.change(b.chats, chatID, true)
}

// UnbanChat удаляет чат из списка блокировок.
func (b *BanList) UnbanChat(chatID int64) error {
	return b.change(b.chats, chatID, false)
}

func (b *BanList) change(ids map[int64]struct{}, id int64, blocked bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, wasBlocked := ids[id]
	if blocked {
		ids[id] = struct{}{}
	} else {
		delete(ids, id)
	}
	if err := b.save(); err != nil {
		if wasBlocked {
			ids[id] = struct{}{}
		} else {
			delete(ids, id)
		}
		return err
	}
	return nil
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
	slices.Sort(result)
	return result
}

func (b *BanList) save() error {
	users := sortedIDs(b.users)
	chats := sortedIDs(b.chats)

	dir := filepath.Dir(b.savePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("создание каталога блокировок: %w", err)
	}

	tmpPath := b.savePath + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		return fmt.Errorf("создание файла блокировок: %w", err)
	}

	if err := json.NewEncoder(f).Encode(fileData{Users: users, Chats: chats}); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("запись списка блокировок: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("закрытие файла блокировок: %w", err)
	}
	if err := os.Rename(tmpPath, b.savePath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("замена файла блокировок: %w", err)
	}

	return nil
}
