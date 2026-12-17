package home

import (
	"fmt"
	"path/filepath"
)

// EggyFlowDir is one account's private EggyFlow recording directory:
// <home>/eggyflow/<account>. The account id is validated here, at the one
// place it becomes a path, by the same rule AccountMemories uses.
func (l Layout) EggyFlowDir(accountID string) (string, error) {
	if !accountIDPattern.MatchString(accountID) {
		return "", fmt.Errorf("account id %q cannot name a directory", accountID)
	}
	return filepath.Join(l.Root, "eggyflow", accountID), nil
}
