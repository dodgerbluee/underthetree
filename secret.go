package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

const sealedPrefix = "enc:v1:"

// loadKey reads the key that encrypts stored secrets, creating it on first use.
// It lives beside the database in its own file, so a copy of the database alone
// does not reveal them.
func loadKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, fmt.Errorf("create %s: %w", path, err)
		}
		_, err = file.Write(key)
		return key, errors.Join(err, file.Sync(), file.Close())
	}
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("%s is damaged: restore it from a backup, or delete it and enter saved secrets again", path)
	}
	return key, nil
}

func (a *app) cipher() (cipher.AEAD, error) {
	block, err := aes.NewCipher(a.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (a *app) seal(secret string) (string, error) {
	if secret == "" {
		return "", nil
	}
	box, err := a.cipher()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, box.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return sealedPrefix + base64.RawStdEncoding.EncodeToString(box.Seal(nonce, nonce, []byte(secret), nil)), nil
}

// unseal also accepts secrets saved before encryption was added.
func (a *app) unseal(stored string) (string, error) {
	encoded, sealed := strings.CutPrefix(stored, sealedPrefix)
	if !sealed {
		return stored, nil
	}
	data, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	box, err := a.cipher()
	if err != nil {
		return "", err
	}
	if len(data) < box.NonceSize() {
		return "", errors.New("stored secret is too short")
	}
	plain, err := box.Open(nil, data[:box.NonceSize()], data[box.NonceSize():], nil)
	return string(plain), err
}
