package memory

import (
	"context"
	"crypto/rand"

	"github.com/google/uuid"
)

// The native store must durably stage and read back the candidate before
// returning. A boot checkpoint may inspect both slots but never change them.
type nextKeyReader interface {
	NextKey(profile string) ([]byte, error)
}
type rotationKeys interface {
	nextKeyReader
	StageKey(profile string, key []byte) error
	FinishKey(profile string, promote []byte) error
}

func (v *snapshot) verifyObjects() error {
	for _, doc := range v.Files {
		if _, err := v.body(doc); err != nil {
			return err
		}
	}
	for _, t := range v.Trash {
		if _, err := v.body(t.Doc); err != nil {
			return err
		}
	}
	return nil
}

// HEAD is the only commit point. Resolve a pending rotation under the same
// file lock as every read/write. Never mix keys between commit and objects,
// try a previous HEAD, or retire a slot on partial verification.
func (s *Store) openHead(ctx context.Context, profile string, v *snapshot) error {
	vault, err := unlock(ctx, s.keys, profile)
	if err != nil {
		return err
	}
	v.vault = vault
	var next []byte
	if keys, ok := s.keys.(nextKeyReader); ok {
		next, err = keys.NextKey(profile)
		if err != nil {
			return Code("LOCKED")
		}
	}
	err = v.load(profile)
	var promote []byte
	if err == Code("LOCKED") && next != nil && v.id != "" {
		v.vault, err = newVault(next)
		if err == nil {
			err = v.load(profile)
		}
		promote = next
	}
	if err != nil {
		return err
	}
	if err = s.bindReceipts(v); err != nil {
		return err
	}
	if next == nil {
		return nil
	}
	if v.id == "" || v.MigrationID == "" {
		return Code("LOCKED")
	}
	if err = v.verifyObjects(); err != nil {
		return err
	}
	if keys, ok := s.keys.(rotationKeys); ok {
		if err = checkAccess(ctx); err != nil {
			return err
		}
		if err = syncDir(v.root, "."); err != nil {
			return err
		}
		return keys.FinishKey(profile, promote)
	}
	return nil
}

// RotateKey preserves logical revisions, receipt IDs and restore deadlines.
// Before Rename a restart keeps the old slot. Afterwards a restart verifies
// the new HEAD, promotes next, then removes the redundant slot. Old immutable
// ciphertext is collected by Maintain, never used as a recovery source.
func (s *Store) RotateKey(ctx context.Context, p Principal) Object {
	keys, ok := s.keys.(rotationKeys)
	if !ok || p.Actor != "ui" {
		return Error("FORBIDDEN")
	}
	return s.transaction(ctx, p, func(v *snapshot) (Object, error) {
		if v.id == "" || v.MigrationID == "" {
			return nil, Code("NOT_READY")
		}
		if err := v.verifyObjects(); err != nil {
			return nil, err
		}
		key := make([]byte, 32)
		rand.Read(key)
		vault, err := newVault(key)
		if err != nil {
			return nil, err
		}
		if err = checkAccess(ctx); err != nil {
			return nil, err
		}
		if err = keys.StageKey(v.Profile, key); err != nil {
			return nil, err
		}
		next := *v
		next.vault = vault
		rewrite := func(doc document) (document, error) {
			if err := checkAccess(ctx); err != nil {
				return document{}, err
			}
			body, err := v.body(doc)
			if err != nil {
				return document{}, err
			}
			doc.ID = uuid.NewString()
			return doc, next.writeObject(doc, body)
		}
		for path, doc := range v.Files {
			if next.Files[path], err = rewrite(doc); err != nil {
				return nil, err
			}
		}
		for id, t := range v.Trash {
			if t.Doc, err = rewrite(t.Doc); err != nil {
				return nil, err
			}
			next.Trash[id] = t
		}
		if err = next.republish(ctx); err != nil {
			return nil, err
		}
		if err = keys.FinishKey(p.ProfileID, key); err != nil {
			return nil, err
		}
		return Object{"ok": true, "revision": next.Revision}, nil
	})
}
