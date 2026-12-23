package secure

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SecretKey is only on the Mac. It never leaves it.
type SecretKey [32]byte

// PublicKey belongs to a SecretKey. The home server has the one of the Mac. With it, tunnel-server can
// check that the other side has the secret key, but nobody can calculate the secret key from it.
type PublicKey [32]byte

// The files with the keys. This works like the files of ssh.
const (
	secretFile     = "key"     // on the Mac, like ~/.ssh/id_ed25519
	publicFile     = "key.pub" // on the Mac, like ~/.ssh/id_ed25519.pub
	registeredFile = "mac.pub" // on the home server, like ~/.ssh/authorized_keys
)

// Folder is where these files normally are.
func Folder() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "home-tunnel")
}

// Public calculates the public key that belongs to the secret key.
func (s SecretKey) Public() PublicKey {
	key, err := ecdh.X25519().NewPrivateKey(s[:])
	if err != nil {
		panic(err) // this cannot happen, because the size is always right
	}
	return PublicKey(key.PublicKey().Bytes())
}

func (p PublicKey) String() string { return base64.StdEncoding.EncodeToString(p[:]) }

// filter is a value that everybody can calculate who knows the public key. So it does not prove who
// somebody is. But strangers do not know it, and tunnel-server can throw their packets away quickly.
func (p PublicKey) filter() []byte {
	sum := sha256.Sum256(append([]byte("tunnel: public key of the Mac"), p[:]...))
	return sum[:]
}

// MakeKeys makes the keys of the Mac and saves them in folder. If there already is a secret key, it keeps
// that one, and made is false.
func MakeKeys(folder string) (public PublicKey, made bool, err error) {
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return public, false, err
	}
	f, err := os.OpenFile(filepath.Join(folder, secretFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		made = true
		var secret SecretKey
		rand.Read(secret[:])
		_, err = fmt.Fprintln(f, base64.StdEncoding.EncodeToString(secret[:]))
		err = errors.Join(err, f.Close())
	}
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return public, false, err
	}
	secret, err := LoadSecretKey(folder)
	if err != nil {
		return public, false, err
	}
	public = secret.Public()
	return public, made, os.WriteFile(filepath.Join(folder, publicFile), []byte(public.String()+"\n"), 0o644)
}

// LoadSecretKey reads the secret key of the Mac.
func LoadSecretKey(folder string) (SecretKey, error) {
	path := filepath.Join(folder, secretFile)
	key, err := load(path, 0o600)
	if errors.Is(err, fs.ErrNotExist) {
		err = fmt.Errorf("this Mac has no key yet (%s). Run this first: tunnel-mac keygen", path)
	}
	return key, err
}

// Register saves the public key of the Mac on the home server. There is only one, so it replaces the last one.
func Register(folder, public string) error {
	key, err := parse(public)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(folder, registeredFile), []byte(PublicKey(key).String()+"\n"), 0o644)
}

// LoadPublicKey reads the public key of the Mac on the home server.
func LoadPublicKey(folder string) (PublicKey, error) {
	path := filepath.Join(folder, registeredFile)
	key, err := load(path, 0o644)
	if errors.Is(err, fs.ErrNotExist) {
		err = fmt.Errorf("the Mac is not registered yet (%s). Run this first: tunnel-server register PUBLIC_KEY", path)
	}
	return key, err
}

// load reads a key from a file. Like ssh, it refuses a file if other accounts have more rights than in mode.
func load(path string, mode fs.FileMode) (key [32]byte, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return key, err
	}
	if info.Mode().Perm()&0o077&^mode != 0 {
		return key, fmt.Errorf("other accounts have too many rights on a key. Run this first: chmod %o %s", mode, path)
	}
	text, err := os.ReadFile(path)
	if err != nil {
		return key, err
	}
	key, err = parse(string(text))
	if err != nil {
		return key, fmt.Errorf("%s: %w", path, err)
	}
	return key, nil
}

// parse reads a key that is written as text (base64).
func parse(text string) (key [32]byte, err error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(b) != len(key) {
		return key, errors.New("this is not a key. A key has 44 characters")
	}
	return [32]byte(b), nil
}
