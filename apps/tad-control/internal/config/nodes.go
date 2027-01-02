// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"littletad/tad-control/internal/proto"
)

// The nodes made on the page: those with a token_sha256. The others are the
// deployment's, and the page leaves them alone.

var reSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// checkNodeID: the id is also the name of the folder of its recordings.
func checkNodeID(id string) error {
	if !reName.MatchString(id) || strings.HasPrefix(id, ".") {
		return errors.New("the node's name: letters, digits and . _ - only, up to 64, and no . in front")
	}
	return nil
}

// AddNode adds a node without accounts; sum is the SHA-256 of its token.
func (s *Store) AddNode(id, sum string) (*Change, error) {
	if err := checkNodeID(id); err != nil {
		return nil, err
	}
	return s.changeFile(func(f *File) error {
		for other := range f.Nodes {
			if strings.EqualFold(other, id) {
				return fmt.Errorf("there is a node %s already", other)
			}
		}
		if f.Nodes == nil {
			f.Nodes = map[string]NodeFile{}
		}
		f.Nodes[id] = NodeFile{Accounts: []proto.Account{}, TokenSHA256: sum}
		return nil
	})
}

var errNotOurs = errors.New("this node was not added on the page, so it is not changed here")

// SetNodeToken replaces the token of a node made on the page.
func (s *Store) SetNodeToken(id, sum string) (*Change, error) {
	return s.change(id, func(n *NodeFile) error {
		if n.TokenSHA256 == "" {
			return errNotOurs
		}
		n.TokenSHA256 = sum
		return nil
	})
}

// DeleteNode deletes a node made on the page that has no accounts.
func (s *Store) DeleteNode(id string) (*Change, error) {
	return s.changeFile(func(f *File) error {
		n, ok := f.Nodes[id]
		switch {
		case !ok:
			return os.ErrNotExist
		case n.TokenSHA256 == "":
			return errNotOurs
		case len(n.Accounts) > 0:
			return errors.New("this node has SIP accounts: delete them first")
		}
		delete(f.Nodes, id)
		return nil
	})
}
