package core

import (
	"errors"

	"github.com/danieljoos/wincred"
)

// Prefix from the first release, kept so that stored passwords are found.
const credPrefix = "WOL:"

type osSecrets struct{}

func (osSecrets) Set(id, v string) error {
	c := wincred.NewGenericCredential(credPrefix + id)
	c.UserName = id
	c.CredentialBlob = []byte(v)
	c.Persist = wincred.PersistLocalMachine
	return c.Write()
}

func (osSecrets) Get(id string) (string, error) {
	c, err := wincred.GetGenericCredential(credPrefix + id)
	if err != nil {
		return "", err
	}
	return string(c.CredentialBlob), nil
}

func (osSecrets) Delete(id string) error {
	c, err := wincred.GetGenericCredential(credPrefix + id)
	if errors.Is(err, wincred.ErrElementNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return c.Delete()
}
