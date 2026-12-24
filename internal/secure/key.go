package secure

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SecretKey is only on the client. It never leaves it.
type SecretKey [32]byte

// PublicKey belongs to a SecretKey. The home server has the one of the client. With it, tunnel-server can
// check that the other side has the secret key, but nobody can calculate the secret key from it.
type PublicKey [32]byte

// The files with the keys. This works like the files of ssh.
const (
	secretFile     = "key"        // on the client, like ~/.ssh/id_ed25519
	publicFile     = "key.pub"    // on the client, like ~/.ssh/id_ed25519.pub
	registeredFile = "client.pub" // on the home server, like ~/.ssh/authorized_keys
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
	sum := sha256.Sum256(append([]byte("tunnel: public key of the client"), p[:]...))
	return sum[:]
}

// Room is the name of the place at the Worker where the client and the home server meet. Both can calculate it,
// but nobody can calculate the public key from it.
func (p PublicKey) Room() string {
	sum := sha256.Sum256(append([]byte("tunnel: room at the Worker"), p[:]...))
	return hex.EncodeToString(sum[:16])
}

var (
	errNoKey         = errors.New("this computer has no key yet. Run this first: tunnel-client -k")
	errNotRegistered = errors.New("no client is registered yet. Run this first: tunnel-server -r PUBLIC_KEY")
)

// MakeKeys makes the keys of the client and saves them in folder. If there already is a secret key, it keeps
// that one, and made is false.
func MakeKeys(folder string) (public PublicKey, made bool, err error) {
	secret, err := LoadSecretKey(folder)
	if errors.Is(err, errNoKey) {
		made = true
		rand.Read(secret[:])
		err = save(folder, secretFile, secret, 0o600)
	}
	if err != nil {
		return public, false, err
	}
	public = secret.Public()
	return public, made, save(folder, publicFile, public, 0o644)
}

// LoadSecretKey reads the secret key of the client.
func LoadSecretKey(folder string) (SecretKey, error) {
	return load(folder, secretFile, 0o600, errNoKey)
}

// Register saves the public key of the client on the home server. There is only one, so it replaces the last
// one.
func Register(folder, public string) error {
	key, err := parse(public)
	if err != nil {
		return err
	}
	return save(folder, registeredFile, key, 0o644)
}

// LoadPublicKey reads the public key of the client on the home server.
func LoadPublicKey(folder string) (PublicKey, error) {
	return load(folder, registeredFile, 0o644, errNotRegistered)
}

// save writes a key to a file. It makes the folder if there is none yet.
func save(folder, name string, key [32]byte, mode fs.FileMode) error {
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(folder, name), []byte(base64.StdEncoding.EncodeToString(key[:])+"\n"), mode)
}

// load reads a key from a file. If there is no file yet, it returns the error notYet. Like ssh, it refuses a
// file if other accounts have more rights than in mode.
func load(folder, name string, mode fs.FileMode, notYet error) (key [32]byte, err error) {
	path := filepath.Join(folder, name)
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return key, fmt.Errorf("%s: %w", path, notYet)
	}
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
