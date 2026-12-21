// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestBucketsDataSourcePaginationParameters(t *testing.T) {
	readBuckets := func(t *testing.T, server http.Handler, model bucketsDataSourceModel) *datasource.ReadResponse {
		t.Helper()
		d := NewBucketsDataSource().(*bucketsDataSource)
		d.client = httptestClient(t, server)
		sch := dataSourceSchemaOf(t, d)
		resp := &datasource.ReadResponse{State: tfsdk.State{Schema: sch}}
		d.Read(context.Background(), datasource.ReadRequest{Config: dataSourceConfig(t, sch, model)}, resp)
		return resp
	}
	emptyModel := func() bucketsDataSourceModel {
		return bucketsDataSourceModel{
			Prefix:            types.StringNull(),
			MaxBuckets:        types.Int64Null(),
			ContinuationToken: types.StringNull(),
			BucketRegion:      types.StringNull(),
			IsTruncated:       types.BoolNull(),
			Buckets:           types.ListNull(types.ObjectType{AttrTypes: bucketSummaryAttrTypes}),
		}
	}

	t.Run("no inputs keeps the plain 1.0.x request and nulls new outputs", func(t *testing.T) {
		var (
			mu        sync.Mutex
			queries   []string
			healthHit int
		)
		server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/rustfs/admin/v3/healthinfo") {
				healthHit++
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"version":"refs/tags/1.0.7"}`))
				return
			}
			mu.Lock()
			queries = append(queries, r.URL.RawQuery)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprint(w, listBucketsPayload)
		})
		resp := readBuckets(t, server, emptyModel())
		requireNoDiagnostics(t, resp.Diagnostics)
		if healthHit != 0 {
			t.Errorf("plain listing queried healthinfo %d times", healthHit)
		}
		if len(queries) != 1 {
			t.Fatalf("queries = %v", queries)
		}
		for _, key := range []string{"prefix=", "max-buckets=", "continuation-token=", "bucket-region="} {
			if strings.Contains(queries[0], key) {
				t.Errorf("plain request query %q unexpectedly carries %s", queries[0], key)
			}
		}
		var got bucketsDataSourceModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		if !got.IsTruncated.IsNull() && got.IsTruncated.ValueBool() {
			t.Error("is_truncated = true on plain response")
		}
		if !got.ContinuationToken.IsNull() {
			t.Errorf("continuation_token = %q, want null", got.ContinuationToken.ValueString())
		}
		var summaries []bucketSummaryModel
		requireNoDiagnostics(t, got.Buckets.ElementsAs(context.Background(), &summaries, false))
		if len(summaries) != 2 || !summaries[0].Region.IsNull() {
			t.Errorf("summaries = %+v", summaries)
		}
	})

	t.Run("configured parameters reach the request and outputs decode", func(t *testing.T) {
		var (
			mu        sync.Mutex
			query     string
			s3Calls   int
			healthHit int
		)
		server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/rustfs/admin/v3/healthinfo") {
				healthHit++
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"version":"refs/tags/1.1.0"}`))
				return
			}
			mu.Lock()
			s3Calls++
			query = r.URL.RawQuery
			mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListAllMyBucketsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
<Owner><ID>rustfs</ID></Owner>
<Buckets>
<Bucket><Name>beta</Name><CreationDate>2026-01-04T11:02:03.000Z</CreationDate><BucketRegion>us-east-1</BucketRegion></Bucket>
</Buckets>
<ContinuationToken>next-token</ContinuationToken>
</ListAllMyBucketsResult>`)
		})
		model := emptyModel()
		model.Prefix = types.StringValue("be")
		model.MaxBuckets = types.Int64Value(1)
		model.ContinuationToken = types.StringValue("prev-token")
		model.BucketRegion = types.StringValue("us-east-1")
		resp := readBuckets(t, server, model)
		requireNoDiagnostics(t, resp.Diagnostics)
		if healthHit != 1 {
			t.Errorf("healthinfo hits = %d, want 1", healthHit)
		}
		if s3Calls != 1 {
			t.Errorf("s3 calls = %d, want 1", s3Calls)
		}
		for _, want := range []string{"prefix=be", "max-buckets=1", "continuation-token=prev-token", "bucket-region=us-east-1"} {
			if !strings.Contains(query, want) {
				t.Errorf("query %q missing %q", query, want)
			}
		}
		var got bucketsDataSourceModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		if got.ContinuationToken.ValueString() != "next-token" || !got.IsTruncated.ValueBool() {
			t.Errorf("pagination state = %q / %v", got.ContinuationToken.ValueString(), got.IsTruncated.ValueBool())
		}
		var summaries []bucketSummaryModel
		requireNoDiagnostics(t, got.Buckets.ElementsAs(context.Background(), &summaries, false))
		if len(summaries) != 1 || summaries[0].Region.ValueString() != "us-east-1" {
			t.Errorf("summaries = %+v", summaries)
		}
	})

	t.Run("old server rejects parameters before S3 request", func(t *testing.T) {
		var s3Calls int
		server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/rustfs/admin/v3/healthinfo") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"version":"refs/tags/1.0.7"}`))
				return
			}
			s3Calls++
			w.WriteHeader(http.StatusOK)
		})
		model := emptyModel()
		model.Prefix = types.StringValue("be")
		resp := readBuckets(t, server, model)
		assertErrorDiagnostic(t, resp.Diagnostics, "Bucket list parameters are not available on this RustFS server", "RustFS 1.0.7")
		if s3Calls != 0 {
			t.Errorf("s3 called %d times on old server", s3Calls)
		}
	})

	t.Run("max_buckets out of range is rejected", func(t *testing.T) {
		model := emptyModel()
		model.MaxBuckets = types.Int64Value(0)
		resp := readBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request %s", r.URL.Path)
		}), model)
		assertErrorDiagnostic(t, resp.Diagnostics, "Invalid max_buckets", "between 1 and 10000")
	})
}

func TestQuotaMetadataReloadProviderSurfaces(t *testing.T) {
	t.Run("resource schema exposes computed-only metadata_reload", func(t *testing.T) {
		sch := resourceSchemaOf(t, NewquotaResource())
		attr, ok := sch.GetAttributes()["metadata_reload"]
		if !ok {
			t.Fatal("missing metadata_reload")
		}
		if !attr.IsComputed() || attr.IsOptional() || attr.IsRequired() {
			t.Errorf("metadata_reload must be computed only: %+v", attr)
		}
		if attr.GetDescription() == "" {
			t.Error("metadata_reload has no description")
		}
	})

	t.Run("datasource schema exposes computed metadata_reload", func(t *testing.T) {
		sch := dataSourceSchemaOf(t, NewQuotaDataSource())
		attr, ok := sch.GetAttributes()["metadata_reload"]
		if !ok {
			t.Fatal("missing metadata_reload")
		}
		if !attr.IsComputed() || attr.IsOptional() || attr.IsRequired() {
			t.Errorf("metadata_reload must be computed only: %+v", attr)
		}
	})

	t.Run("create mirrors mutation metadata_reload and read clears it on GET", func(t *testing.T) {
		setBody := `{"bucket":"b","quota":100,"quota_type":"HARD","metadata_reload":{"status":"complete","unconfirmed_peers":[]}}`
		getBody := `{"bucket":"b","quota":100,"quota_type":"HARD"}`
		client, _ := routedClient(t,
			requestRoute{method: http.MethodPut, pathContains: "/quota/b", status: http.StatusOK, body: setBody},
			requestRoute{method: http.MethodGet, pathContains: "/quota/b", status: http.StatusOK, body: getBody},
		)
		h := newCRUDHarness(t, NewquotaResource(), client)
		plan := &quotaResourceModel{
			Bucket:         types.StringValue("b"),
			Quota:          types.Int64Value(100),
			MetadataReload: types.StringNull(),
		}
		createResp := h.create(plan)
		requireNoDiagnostics(t, createResp.Diagnostics)
		assertStateString(t, createResp.State, path.Root("metadata_reload"), "complete")

		readResp := h.read(&quotaResourceModel{
			Bucket:         types.StringValue("b"),
			Quota:          types.Int64Value(100),
			MetadataReload: types.StringValue("complete"),
		})
		requireNoDiagnostics(t, readResp.Diagnostics)
		var got quotaResourceModel
		requireNoDiagnostics(t, readResp.State.Get(context.Background(), &got))
		if !got.MetadataReload.IsNull() {
			t.Errorf("metadata_reload = %q after GET, want null", got.MetadataReload.ValueString())
		}
	})

	t.Run("datasource reports metadata_reload when server sends it", func(t *testing.T) {
		client, _ := routedClient(t, requestRoute{
			method: http.MethodGet, pathContains: "/quota/b", status: http.StatusOK,
			body: `{"bucket":"b","quota":100,"quota_type":"HARD","metadata_reload":{"status":"incomplete","unconfirmed_peers":["p"]}}`,
		})
		sch := dataSourceSchemaOf(t, NewQuotaDataSource())
		d := NewQuotaDataSource().(*quotaDataSource)
		configureResp := &datasource.ConfigureResponse{}
		d.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: client}, configureResp)
		requireNoDiagnostics(t, configureResp.Diagnostics)
		resp := &datasource.ReadResponse{State: tfsdk.State{Schema: sch}}
		d.Read(context.Background(), datasource.ReadRequest{Config: dataSourceConfig(t, sch, quotaDataSourceModel{Bucket: types.StringValue("b")})}, resp)
		requireNoDiagnostics(t, resp.Diagnostics)
		var got quotaDataSourceModel
		requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
		if got.MetadataReload.ValueString() != "incomplete" {
			t.Errorf("metadata_reload = %q", got.MetadataReload.ValueString())
		}
	})
}

func TestScannerDeleteRecoveryStatusProvider(t *testing.T) {
	sch := dataSourceSchemaOf(t, NewScannerStatusDataSource())
	for _, name := range []string{
		"delete_recovery_pending_keys", "delete_recovery_in_flight", "delete_recovery_missing_quorum_waiters",
		"delete_recovery_blocked", "delete_recovery_corrupt", "delete_recovery_failed", "delete_recovery_rescan_pending",
	} {
		attr, ok := sch.GetAttributes()[name]
		if !ok {
			t.Errorf("missing attribute %q", name)
			continue
		}
		if !attr.IsComputed() || attr.GetDescription() == "" {
			t.Errorf("attribute %q must be computed with a description", name)
		}
	}

	payload := `{"enabled":true,"metrics":{"current_cycle":1},"cycle_schedule":{},"cycle_recovery":{},"data_movement_pause":{},"pause_backlog":{},"delete_recovery_status":{"pending_keys":4,"in_flight":1,"missing_quorum_waiters":2,"blocked":1,"corrupt":0,"failed":1,"rescan_pending":true}}`
	srv, _ := newRecorderServer(t, http.StatusOK, payload)
	d := NewScannerStatusDataSource().(*ScannerStatusDataSource)
	d.client = newUnitAllClient(srv)
	resp := readScannerStatus(t, d, sch)
	requireNoDiagnostics(t, resp.Diagnostics)
	var got ScannerStatusDataSourceModel
	requireNoDiagnostics(t, resp.State.Get(context.Background(), &got))
	if got.DeleteRecoveryPendingKeys.ValueInt64() != 4 || got.DeleteRecoveryInFlight.ValueInt64() != 1 ||
		got.DeleteRecoveryMissingQuorumWaiters.ValueInt64() != 2 || got.DeleteRecoveryBlocked.ValueInt64() != 1 ||
		got.DeleteRecoveryFailed.ValueInt64() != 1 || !got.DeleteRecoveryRescanPending.ValueBool() {
		t.Errorf("delete recovery state = %+v", got)
	}

	oldSrv, _ := newRecorderServer(t, http.StatusOK, scannerStatusTestPayload)
	oldD := NewScannerStatusDataSource().(*ScannerStatusDataSource)
	oldD.client = newUnitAllClient(oldSrv)
	oldResp := readScannerStatus(t, oldD, sch)
	requireNoDiagnostics(t, oldResp.Diagnostics)
	var oldGot ScannerStatusDataSourceModel
	requireNoDiagnostics(t, oldResp.State.Get(context.Background(), &oldGot))
	for name, value := range map[string]interface{ IsNull() bool }{
		"pending_keys":           oldGot.DeleteRecoveryPendingKeys,
		"in_flight":              oldGot.DeleteRecoveryInFlight,
		"missing_quorum_waiters": oldGot.DeleteRecoveryMissingQuorumWaiters,
		"blocked":                oldGot.DeleteRecoveryBlocked,
		"corrupt":                oldGot.DeleteRecoveryCorrupt,
		"failed":                 oldGot.DeleteRecoveryFailed,
		"rescan_pending":         oldGot.DeleteRecoveryRescanPending,
	} {
		if !value.IsNull() {
			t.Errorf("delete_recovery_%s not null on old payload", name)
		}
	}
}

func TestAccBucketsDataSourceParameters(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	prefix := fmt.Sprintf("tf-test-buckets-param-%d", acctest.RandInt())
	config := testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_bucket" "a" {
  name = "%s-a"
}

resource "rustfs_bucket" "b" {
  name = "%s-b"
}

data "rustfs_buckets" "test" {
  prefix      = "%s"
  max_buckets = 1
  depends_on  = [rustfs_bucket.a, rustfs_bucket.b]
}
`, prefix, prefix, prefix)

	tfresource.ParallelTest(t, tfresource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: config,
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr("data.rustfs_buckets.test", "is_truncated", "true"),
					tfresource.TestCheckResourceAttrSet("data.rustfs_buckets.test", "continuation_token"),
					tfresource.TestCheckResourceAttr("data.rustfs_buckets.test", "buckets.#", "1"),
				),
			},
		},
	})
}

func TestAccQuotaMetadataReload(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	bucket := fmt.Sprintf("tf-test-quota-reload-%d", acctest.RandInt())
	config := testAccProviderConfig() + fmt.Sprintf(`
resource "rustfs_bucket" "test" {
  name = "%s"
}

resource "rustfs_quota" "test" {
  bucket     = rustfs_bucket.test.name
  quota      = 1024
  depends_on = [rustfs_bucket.test]
}
`, bucket)

	tfresource.ParallelTest(t, tfresource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: config,
				Check: tfresource.ComposeTestCheckFunc(
					tfresource.TestCheckResourceAttr("rustfs_quota.test", "quota", "1024"),
					tfresource.TestCheckResourceAttrSet("rustfs_quota.test", "metadata_reload"),
				),
			},
		},
	})
}

func TestAccScannerDeleteRecoveryStatus(t *testing.T) {
	testAccSkipUnlessServerVersion(t, rustfs.Version{Major: 1, Minor: 1, Patch: 0})
	config := testAccProviderConfig() + `
data "rustfs_scanner_status" "test" {}
`
	tfresource.ParallelTest(t, tfresource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: config,
				Check:  tfresource.TestCheckResourceAttrSet("data.rustfs_scanner_status.test", "status_json"),
			},
		},
	})
}
