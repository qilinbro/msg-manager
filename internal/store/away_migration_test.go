package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/qilinbro/msg-manager/migrations"
)

// Before the branches converged, the away preview and upstream WeChat both
// used migration 4. Upgrade a real preview layout without losing its work.
func TestAwayPreviewV4UpgradePreservesTasksAndAddsWeChat(t *testing.T) {
	verifyAwayPreviewUpgrade(t, 4)
}

func TestAwayForkV6UpgradePreservesTasksAndAddsProfiles(t *testing.T) {
	verifyAwayPreviewUpgrade(t, 6)
}

func verifyAwayPreviewUpgrade(t *testing.T, oldVersion int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "old-away.db")
	legacy := legacyV3Store(t, path)
	raw, err := migrations.Files.ReadFile("0012_away.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.db.Exec(string(raw)); err != nil {
		t.Fatal(err)
	}
	if oldVersion == 6 {
		for _, name := range []string{"0004_wechat_source.sql", "0005_wechat_monitor.sql"} {
			contents, err := migrations.Files.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = legacy.db.Exec(string(contents)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := legacy.db.Exec(`INSERT INTO schema_migrations VALUES(5,'fixture'),(6,'fixture')`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := legacy.db.Exec(`INSERT INTO schema_migrations VALUES(4,'2026-11-12T00:00:00Z');
 INSERT INTO connections(id,workspace_id,platform,account_id,display_name,source) VALUES('c','local-default','email','fixture','fixture','imap');
 INSERT INTO contacts VALUES('p','local-default','c','sender','fixture');
 INSERT INTO conversations(id,workspace_id,connection_id,contact_id,peer_id,title) VALUES('v','local-default','c','p','sender','fixture');
 INSERT INTO messages(id,workspace_id,conversation_id,external_id,direction,body,occurred_at,is_read,source,email_json) VALUES('m','local-default','v','mail','incoming','Send the public demo by 18:00 Beijing time today.','2026-11-12T06:00:00Z',0,'imap','{"subject":"Public demo","from_address":"sender@example.test","folder":"INBOX"}')`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	session := AwaySession{ID: "legacy", StartedAt: now, EndsAt: now.Add(time.Hour), Sender: "sender@example.test", AccountKey: "fixture", ModelKey: "fixture", UIDValidity: 7, NextUID: 42}
	if err := legacy.StartAway(session); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.db.Exec(`INSERT INTO away_tasks(id,session_id,received_ms,title,requirements,deadline,evidence,draft,state,done) VALUES('m','legacy',?,'Public demo','["60 second video"]','2026-11-12T18:00:00+08:00','Send the public demo by 18:00 Beijing time today.','Saved edited reply','ready',1)`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	before, err := legacy.AwaySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	graph := snapshotV3Data(t, legacy.db)
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	after, err := upgraded.AwaySnapshot()
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("away task, evidence, draft, events or cursor changed", err)
	}
	if !reflect.DeepEqual(graph, snapshotV3Data(t, upgraded.db)) {
		t.Fatal("message or AI graph changed")
	}
	var version int
	if err := upgraded.db.QueryRow(`SELECT max(version) FROM schema_migrations`).Scan(&version); err != nil || version != latestSchemaVersion {
		t.Fatal("schema not upgraded", err)
	}
	if _, err := upgraded.ImportWeChat(wechatBatch("wxid_self")); err != nil {
		t.Fatal("wechat provenance unavailable", err)
	}
	if err := upgraded.SaveWechatMonitor(context.Background(), "wxid_self", WechatMonitorSettings{Enabled: true, PeerIDs: []string{"wxid_peer"}, IntervalSeconds: 30}); err != nil {
		t.Fatal(err)
	}
	var profiles, migrations int
	if err := upgraded.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='contact_profiles'`).Scan(&profiles); err != nil || profiles != 1 {
		t.Fatal("contact profiles migration missing", err)
	}
	if err := upgraded.db.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&migrations); err != nil || migrations != latestSchemaVersion {
		t.Fatal("migration history has gaps", err)
	}
	if err := migrate(upgraded.db); err != nil {
		t.Fatal("repeat open must be idempotent", err)
	}
}

// Construct the main v11 layout using exactly the existing SQL manifests.
func TestMainV11UpgradeAddsAwayWithoutReplacingProfiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main-v11.db")
	old := legacyV3Store(t, path)
	for i, name := range []string{"0004_wechat_source.sql", "0005_wechat_monitor.sql", "0006_contact_profiles.sql", "0007_qq_milky_monitor.sql", "0008_ai_model_config.sql", "0009_profile_links.sql", "0010_daily_digest.sql", "0011_wechat_group_conversations.sql"} {
		raw, err := migrations.Files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = old.db.Exec(string(raw)); err != nil {
			t.Fatal(name, err)
		}
		if _, err = old.db.Exec(`INSERT INTO schema_migrations VALUES(?,'main fixture')`, i+4); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.db.Exec(`INSERT INTO connections(id,workspace_id,platform,account_id,display_name,source) VALUES('c','local-default','email','fixture','fixture','imap');
INSERT INTO contacts VALUES('p','local-default','c','sender','fixture');
INSERT INTO conversations(id,workspace_id,connection_id,contact_id,peer_id,title) VALUES('v','local-default','c','p','sender','fixture');
INSERT INTO contact_profiles(conversation_id,workspace_id,connection_id,contact_id,manual_notes,updated_at) VALUES('v','local-default','c','p','retained fixture note','fixture');`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var note string
	if err := s.db.QueryRow(`SELECT manual_notes FROM contact_profiles WHERE conversation_id='v'`).Scan(&note); err != nil || note != "retained fixture note" {
		t.Fatal(note, err)
	}
	var unchanged int
	if err := s.db.QueryRow(`SELECT count(*) FROM schema_migrations WHERE applied_at='main fixture'`).Scan(&unchanged); err != nil || unchanged != 8 {
		t.Fatal(unchanged, err)
	}
	if _, err := s.AwaySnapshot(); err != nil {
		t.Fatal(err)
	}
	if err := migrate(s.db); err != nil {
		t.Fatal(err)
	}
}
