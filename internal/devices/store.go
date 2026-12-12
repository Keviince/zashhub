// Package devices persists a single instance's device inventory.
package devices

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

var (
	ErrNotFound = errors.New("设备不存在，请刷新设备列表")
	errRead     = errors.New("无法读取设备文件，请检查数据目录和权限")
	errWrite    = errors.New("设备记录未保存，请检查数据目录权限和磁盘空间")
	errCorrupt  = errors.New("设备文件已损坏或加密密钥不正确，请检查原密钥和备份")
	errChanged  = errors.New("设备文件已在服务外发生变化，已停止写入，请检查文件和服务实例")
)

type Device struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	URL       string `json:"url"`
	Group     string `json:"group"`
	Secret    string `json:"-"`
	HasSecret bool   `json:"hasSecret"`
}

type Input struct {
	Name   string  `json:"name"`
	Kind   string  `json:"kind"`
	URL    string  `json:"url"`
	Group  string  `json:"group"`
	Secret *string `json:"secret"` // nil preserves, "" explicitly clears
}

// Only the encrypted file uses this representation.
type diskRecord struct {
	Device
	Credential string `json:"secret"`
}

type Store struct {
	mu     sync.RWMutex
	path   string
	aead   cipher.AEAD
	digest [sha256.Size]byte
	rows   []Device
}

// The version is authenticated as additional data. NewGCMWithRandomNonce
// generates a fresh 96-bit nonce and prepends it to each ciphertext.
const header = "ZASHHUB\x01"

func Open(dir string, key []byte) (*Store, error) {
	if len(key) != 32 {
		return nil, errors.New("设备加密密钥必须为 32 字节")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, errWrite
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, errWrite
	}
	s := &Store{path: filepath.Join(dir, "devices.enc"), aead: gcm}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		if err := s.commit([]Device{}); err != nil {
			return nil, err
		}
		return s, nil
	}
	if err != nil {
		return nil, errRead
	}
	if !bytes.HasPrefix(data, []byte(header)) {
		return nil, errCorrupt
	}
	plain, err := s.aead.Open(nil, nil, data[len(header):], []byte(header))
	if err != nil {
		return nil, errCorrupt
	}
	var stored []diskRecord
	if json.Unmarshal(plain, &stored) != nil || stored == nil {
		return nil, errCorrupt
	}
	s.rows = make([]Device, 0, len(stored))
	seen := make(map[string]bool, len(stored))
	for _, row := range stored {
		id, err := hex.DecodeString(row.ID)
		if err != nil || len(id) != 16 || seen[row.ID] {
			return nil, errCorrupt
		}
		seen[row.ID] = true
		d, err := prepare(Device{ID: row.ID}, Input{
			Name: row.Name, Kind: row.Kind, URL: row.URL, Group: row.Group, Secret: &row.Credential,
		})
		if err != nil {
			return nil, errCorrupt
		}
		s.rows = append(s.rows, d)
	}
	s.digest = sha256.Sum256(data)
	return s, nil
}

func (s *Store) List() []Device {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.rows)
}

func (s *Store) index(id string) int {
	return slices.IndexFunc(s.rows, func(d Device) bool { return d.ID == id })
}

func (s *Store) Get(id string) (Device, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	i := s.index(id)
	if i == -1 {
		return Device{}, false
	}
	return s.rows[i], true
}

func (s *Store) Save(id string, in Input) (Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	var prev Device
	if id != "" {
		if i == -1 {
			return Device{}, ErrNotFound
		}
		prev = s.rows[i]
	} else {
		var buf [16]byte
		rand.Read(buf[:])
		prev.ID = hex.EncodeToString(buf[:])
	}
	d, err := prepare(prev, in)
	if err != nil {
		return Device{}, err
	}
	next := slices.Clone(s.rows)
	if i == -1 {
		next = append(next, d)
	} else {
		next[i] = d
	}
	if err := s.commit(next); err != nil {
		return Device{}, err
	}
	return d, nil
}

func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i == -1 {
		return ErrNotFound
	}
	return s.commit(slices.Delete(slices.Clone(s.rows), i, i+1))
}

// commit runs under the write lock. Do not replace a file modified behind
// this instance's back, or change the in-memory snapshot before rename.
func (s *Store) commit(next []Device) error {
	if s.rows != nil {
		current, err := os.ReadFile(s.path)
		if err != nil || sha256.Sum256(current) != s.digest {
			return errChanged
		}
	}
	records := make([]diskRecord, len(next))
	for i, d := range next {
		records[i] = diskRecord{Device: d, Credential: d.Secret}
	}
	plain, err := json.Marshal(records)
	if err != nil {
		return errWrite
	}
	data := s.aead.Seal([]byte(header), nil, plain, []byte(header))
	dir := filepath.Dir(s.path)
	f, err := os.CreateTemp(dir, ".devices-*.tmp") // owner-only mode 0600
	if err != nil {
		return errWrite
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || os.Rename(f.Name(), s.path) != nil {
		return errWrite
	}
	if parent, err := os.Open(dir); err == nil {
		_ = parent.Sync() // best effort on platforms without directory sync
		_ = parent.Close()
	}
	s.rows, s.digest = next, sha256.Sum256(data)
	return nil
}
