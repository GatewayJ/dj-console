package console

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
	"juicefs-console/internal/postgres"
	"juicefs-console/internal/postgres/pgschema"
	"juicefs-console/internal/postgres/statestore"
	"juicefs-console/internal/storageiam"
)

func (s *server) saveDestroy(ctx context.Context, name string, intent statestore.DestroyIntent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.SaveDestroy(ctx, name, intent); err != nil {
		return err
	}
	s.records.Destroys[name] = intent
	return nil
}

func (s *server) destroyVolume(ctx context.Context, p filesystem.Profile, uuid string, cleanupOnly bool) error {
	owner, err := s.ownerProfile(p)
	if err != nil {
		return err
	}
	s.mu.Lock()
	intent, pending := s.records.Destroys[p.Name]
	s.mu.Unlock()
	if pending && (intent.UUID != uuid || intent.Endpoint != profileEndpoint(p) || intent.Claim != p.SchemaClaim) {
		return errors.New("销毁记录与当前卷不符")
	}
	// Older independent volumes use the mount account to own their metadata tables.
	// The issuer owns the schema and can still check it after the role is removed.
	issuerProfile := owner
	if p.Independent && p.MountAccess == "" {
		issuerProfile, err = s.issuerProfile(p)
		if err != nil {
			return err
		}
	}
	probe := owner
	if intent.MetadataGone {
		probe = issuerProfile
	}
	raw, err := s.runtime.SDK(ctx, probe, jfsclient.Request{Operation: "destroy-identity"})
	if err != nil {
		return err
	}
	var current *string
	if err = json.Unmarshal(raw, &current); err != nil {
		return err
	}
	if current == nil && !pending || current != nil && (*current != uuid || intent.MetadataGone) {
		return errors.New("卷 UUID 与销毁记录不符")
	}
	if current != nil && cleanupOnly {
		return errors.New("卷仍然存在，请核对后重新提交销毁任务")
	}
	if !intent.MetadataGone {
		if !pending {
			intent = statestore.DestroyIntent{Endpoint: profileEndpoint(p), Claim: p.SchemaClaim, UUID: uuid}
			if err = s.saveDestroy(ctx, p.Name, intent); err != nil {
				return err
			}
		}
		if current != nil {
			if _, err = s.runtime.Command(ctx, owner, "destroy", "destroy", "--yes", owner.MetaURL, uuid); err != nil {
				return err
			}
		}
		intent.MetadataGone = true
		if err = s.saveDestroy(ctx, p.Name, intent); err != nil {
			return err
		}
	}
	if p.ScopedS3 {
		address, ok := strings.CutSuffix(p.Bucket, "/"+p.Name)
		if !ok {
			return errors.New("卷存储地址无效")
		}
		endpoint, err := s.createDefaults.EndpointFor(address)
		if err != nil {
			return err
		}
		issuer, err := storageiam.New(endpoint.Endpoint, endpoint.Account())
		if err != nil {
			return err
		}
		if err = issuer.Remove(ctx, p.Auth.AccessKey); err != nil {
			return err
		}
		if owner.Auth.AccessKey != p.Auth.AccessKey {
			if err = issuer.Remove(ctx, owner.Auth.AccessKey); err != nil {
				return err
			}
		}
	}
	if p.SchemaClaim != "" {
		login := postgres.Login{URL: issuerProfile.MetaURL, Password: issuerProfile.MetadataPassword()}
		return pgschema.Release(ctx, login, p.Name, p.SchemaClaim, p.Independent, p.MountAccess != "")
	}
	return nil
}

// Resume cleanup after a restart. A live filesystem always requires an explicit
// destroy request, even when a prior request was interrupted.
func (s *server) resumeDestroyCleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, intent := range s.records.Destroys {
		p, err := s.lookupLocked(name)
		if err != nil || profileEndpoint(p) != intent.Endpoint || p.SchemaClaim != intent.Claim {
			continue
		}
		a := action{Op: "destroy", UUID: intent.UUID, cleanupOnly: true}
		j := s.newJob(name, a)
		s.jobList = append(s.jobList, j)
		s.runJob(p, j, a)
	}
}
