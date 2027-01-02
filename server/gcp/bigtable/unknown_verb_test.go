package bigtable_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	bt "google.golang.org/api/bigtableadmin/v2"
)

// TestUnknownVerbIsRejected sends unknown custom verbs on top of otherwise
// valid calls: each must be a 404 and leave the stored resources alone.
func TestUnknownVerbIsRejected(t *testing.T) {
	svc, ts := newSDKClientServer(t)
	inst := createAppInstance(t, svc)
	cluster := inst + "/clusters/c1"
	table := inst + "/tables/t1"
	profile := inst + "/appProfiles/ap1"
	backup := cluster + "/backups/b1"

	// The last cluster of an instance cannot be deleted, so c1 needs a sibling
	// for a stray DELETE to be able to remove it.
	op, err := svc.Projects.Instances.Clusters.Create(inst, &bt.Cluster{
		Location: "projects/" + project + "/locations/us-east1-b", ServeNodes: 3,
	}).ClusterId("c2").Do()
	if err != nil {
		t.Fatalf("Clusters.Create: %v", err)
	}

	if _, err := svc.Projects.Instances.Tables.Create(inst, &bt.CreateTableRequest{TableId: "t1"}).Do(); err != nil {
		t.Fatalf("Tables.Create: %v", err)
	}

	if _, err := svc.Projects.Instances.AppProfiles.Create(inst, &bt.AppProfile{
		MultiClusterRoutingUseAny: &bt.MultiClusterRoutingUseAny{},
	}).AppProfileId("ap1").Do(); err != nil {
		t.Fatalf("AppProfiles.Create: %v", err)
	}

	if _, err := svc.Projects.Instances.Clusters.Backups.Create(cluster, &bt.Backup{
		SourceTable: table, ExpireTime: "2030-01-01T00:00:00Z",
	}).BackupId("b1").Do(); err != nil {
		t.Fatalf("Backups.Create: %v", err)
	}

	tests := []struct {
		method, path, body string
	}{
		{http.MethodGet, cluster + ":bogus", ""},
		{http.MethodPut, cluster + ":bogus", `{"serveNodes":9}`},
		{http.MethodPatch, cluster + ":bogus", `{"serveNodes":9}`},
		{http.MethodDelete, cluster + ":bogus", ""},
		{http.MethodGet, inst + "/clusters:bogus", ""},
		{http.MethodPost, inst + "/clusters:bogus?clusterId=c3", `{"serveNodes":3}`},
		{http.MethodDelete, table + ":bogus", ""},
		{http.MethodGet, inst + "/tables:bogus", ""},
		{http.MethodPost, inst + "/tables:bogus", `{"tableId":"t2"}`},
		{http.MethodGet, inst + "/tables:restore", ""},
		{http.MethodGet, profile + ":bogus", ""},
		{http.MethodPatch, profile + ":bogus", `{"description":"changed"}`},
		{http.MethodDelete, profile + ":bogus", ""},
		{http.MethodGet, inst + "/appProfiles:bogus", ""},
		{http.MethodPost, inst + "/appProfiles:bogus?appProfileId=ap2", `{"multiClusterRoutingUseAny":{}}`},
		{http.MethodDelete, backup + ":bogus", ""},
		{http.MethodGet, cluster + "/backups:bogus", ""},
		{http.MethodPost, cluster + "/backups:bogus?backupId=b2", `{"sourceTable":"` + table + `","expireTime":"2030-01-01T00:00:00Z"}`},
		{http.MethodDelete, inst + ":bogus", ""},
		{http.MethodGet, op.Name + ":bogus", ""},
	}

	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), tc.method, ts.URL+"/v2/"+tc.path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}

			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatalf("do: %v", err)
			}
			defer resp.Body.Close() //nolint:errcheck // test helper

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}

			if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "unsupported verb: ") {
				t.Fatalf("got %d %s, want 404 unsupported verb", resp.StatusCode, body)
			}
		})
	}

	clusters, err := svc.Projects.Instances.Clusters.List(inst).Do()
	if err != nil || len(clusters.Clusters) != 2 {
		t.Fatalf("Clusters.List: %v %+v, want c1 and c2", err, clusters)
	}

	c1, err := svc.Projects.Instances.Clusters.Get(cluster).Do()
	if err != nil || c1.ServeNodes != 3 {
		t.Fatalf("Clusters.Get: %v %+v, want 3 nodes", err, c1)
	}

	tables, err := svc.Projects.Instances.Tables.List(inst).Do()
	if err != nil || len(tables.Tables) != 1 || tables.Tables[0].Name != table {
		t.Fatalf("Tables.List: %v %+v, want only t1", err, tables)
	}

	profiles, err := svc.Projects.Instances.AppProfiles.List(inst).Do()
	if err != nil || len(profiles.AppProfiles) != 1 || profiles.AppProfiles[0].Description != "" {
		t.Fatalf("AppProfiles.List: %v %+v, want only an unchanged ap1", err, profiles)
	}

	backups, err := svc.Projects.Instances.Clusters.Backups.List(cluster).Do()
	if err != nil || len(backups.Backups) != 1 {
		t.Fatalf("Backups.List: %v %+v, want only b1", err, backups)
	}

	// The same calls without the verb still work.
	if _, err := svc.Projects.Instances.Clusters.Backups.Delete(backup).Do(); err != nil {
		t.Fatalf("Backups.Delete: %v", err)
	}

	if _, err := svc.Projects.Instances.Clusters.Delete(cluster).Do(); err != nil {
		t.Fatalf("Clusters.Delete: %v", err)
	}

	if _, err := svc.Projects.Instances.Tables.Create(inst, &bt.CreateTableRequest{TableId: "t2"}).Do(); err != nil {
		t.Fatalf("Tables.Create t2: %v", err)
	}
}
