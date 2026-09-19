//go:build !windows || !amd64

package winraw

import (
	"errors"

	"github.com/andy-ahmedov/mafia/internal/input"
)

func New() (input.Source, error) {
	return nil, errors.New("Raw Input доступен только в Windows x64")
}
