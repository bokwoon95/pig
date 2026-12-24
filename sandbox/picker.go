//go:build !windows

package sandbox

import (
	"context"
	"errors"
)

const pickerAvailable = false

func pickFolders(context.Context, string) ([]string, error) {
	return nil, errors.New("native folder picker is only available on Windows; enter the folder path manually")
}

func RunFolderPicker(string) error {
	return errors.New("native folder picker is only available on Windows")
}
