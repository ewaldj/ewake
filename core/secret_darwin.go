package core

import (
	"errors"

	"github.com/keybase/go-keychain"
)

// Service name from the first release, kept so that stored passwords are found.
const secretService = "WOL"

type osSecrets struct{}

func item(id string, b []byte) keychain.Item {
	it := keychain.NewGenericPassword(secretService, id, "ewake credentials", b, "")
	it.SetSynchronizable(keychain.SynchronizableNo)
	it.SetAccessible(keychain.AccessibleWhenUnlocked)
	return it
}

func (osSecrets) Set(id, v string) error {
	err := keychain.AddItem(item(id, []byte(v)))
	if errors.Is(err, keychain.ErrorDuplicateItem) {
		q := keychain.NewItem()
		q.SetSecClass(keychain.SecClassGenericPassword)
		q.SetService(secretService)
		q.SetAccount(id)
		u := keychain.NewItem()
		u.SetData([]byte(v))
		err = keychain.UpdateItem(q, u)
	}
	return err
}

func (osSecrets) Get(id string) (string, error) {
	b, err := keychain.GetGenericPassword(secretService, id, "", "")
	if err == nil && b == nil {
		err = errors.New("No password found in the keychain")
	}
	return string(b), err
}

func (osSecrets) Delete(id string) error {
	err := keychain.DeleteGenericPasswordItem(secretService, id)
	if errors.Is(err, keychain.ErrorItemNotFound) {
		return nil
	}
	return err
}
