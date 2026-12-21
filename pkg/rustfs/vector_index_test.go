// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/caberdo/terraform-provider-rustfs/pkg/rustfs"
)

const testVectorIndexARN = "arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/idx-1"

func TestVectorIndexCreateReadDelete(t *testing.T) {
	var bodies []string
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body := lastRequestBody(r)
		bodies = append(bodies, body)
		switch r.URL.Path {
		case "/CreateIndex":
			writeVectorJSON(w, `{"indexArn":"`+testVectorIndexARN+`"}`)
		case "/GetIndex":
			writeVectorJSON(w, `{"index":{"vectorBucketName":"vectors-a","indexName":"idx-1","indexArn":"`+
				testVectorIndexARN+`","creationTime":1700000000.0,"dataType":"float32","dimension":128,`+
				`"distanceMetric":"cosine","metadataConfiguration":{"nonFilterableMetadataKeys":["private"],`+
				`"textSearchConfigurations":[{"metadataKey":"body","language":"en","status":"ACTIVE"}]},`+
				`"encryptionConfiguration":{"sseType":"aws:kms","kmsKeyArn":"arn:aws:kms:us-east-1:123456789012:key/abc"},`+
				`"indexMode":"ENHANCED"}}`)
		case "/DeleteIndex":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	service := env.service()
	ctx := context.Background()

	input := rustfs.CreateVectorIndexInput{
		VectorBucketName: "vectors-a",
		Name:             "idx-1",
		DataType:         "float32",
		Dimension:        128,
		DistanceMetric:   "cosine",
		MetadataConfiguration: &rustfs.VectorIndexMetadataConfiguration{
			NonFilterableMetadataKeys: []string{"private"},
			TextSearchConfigurations: []rustfs.VectorTextSearchConfiguration{
				{MetadataKey: "body", Language: "en"},
			},
		},
		EncryptionConfiguration: &rustfs.VectorIndexEncryptionConfiguration{
			SSEType:   "aws:kms",
			KMSKeyARN: "arn:aws:kms:us-east-1:123456789012:key/abc",
		},
	}
	created, err := service.CreateVectorIndex(ctx, input)
	if err != nil {
		t.Fatalf("CreateVectorIndex: %v", err)
	}
	if created.ARN != testVectorIndexARN || created.Name != "idx-1" || created.Dimension != 128 {
		t.Errorf("CreateVectorIndex = %+v", created)
	}

	createBody := decodeVectorBody(t, bodies[0])
	for key, want := range map[string]any{
		"vectorBucketName": "vectors-a",
		"indexName":        "idx-1",
		"dataType":         "float32",
		"distanceMetric":   "cosine",
	} {
		if createBody[key] != want {
			t.Errorf("CreateIndex body[%q] = %v, want %v", key, createBody[key], want)
		}
	}
	if createBody["dimension"] != float64(128) {
		t.Errorf("CreateIndex dimension = %v", createBody["dimension"])
	}
	metadata := createBody["metadataConfiguration"].(map[string]any)
	keys := metadata["nonFilterableMetadataKeys"].([]any)
	if len(keys) != 1 || keys[0] != "private" {
		t.Errorf("CreateIndex nonFilterableMetadataKeys = %v", keys)
	}
	text := metadata["textSearchConfigurations"].([]any)[0].(map[string]any)
	if text["metadataKey"] != "body" || text["language"] != "en" {
		t.Errorf("CreateIndex textSearchConfigurations = %v", text)
	}
	if _, present := text["status"]; present {
		t.Errorf("CreateIndex must not send status, got %v", text)
	}
	encryption := createBody["encryptionConfiguration"].(map[string]any)
	if encryption["sseType"] != "aws:kms" || encryption["kmsKeyArn"] != "arn:aws:kms:us-east-1:123456789012:key/abc" {
		t.Errorf("CreateIndex encryptionConfiguration = %v", encryption)
	}

	got, err := service.GetVectorIndex(ctx, "vectors-a", "idx-1")
	if err != nil {
		t.Fatalf("GetVectorIndex: %v", err)
	}
	if got.Name != "idx-1" || got.VectorBucketName != "vectors-a" || got.ARN != testVectorIndexARN {
		t.Errorf("GetVectorIndex identity = %+v", got)
	}
	if got.CreatedAt() != "2023-11-14T22:13:20Z" {
		t.Errorf("GetVectorIndex creation = %q", got.CreatedAt())
	}
	if got.DataType != "float32" || got.Dimension != 128 || got.DistanceMetric != "cosine" || got.IndexMode != "ENHANCED" {
		t.Errorf("GetVectorIndex = %+v", got)
	}
	if got.MetadataConfiguration == nil || len(got.MetadataConfiguration.NonFilterableMetadataKeys) != 1 ||
		len(got.MetadataConfiguration.TextSearchConfigurations) != 1 ||
		got.MetadataConfiguration.TextSearchConfigurations[0].Status != "ACTIVE" {
		t.Errorf("GetVectorIndex metadata = %+v", got.MetadataConfiguration)
	}
	if got.EncryptionConfiguration == nil || got.EncryptionConfiguration.SSEType != "aws:kms" {
		t.Errorf("GetVectorIndex encryption = %+v", got.EncryptionConfiguration)
	}
	if bodies[1] != `{"vectorBucketName":"vectors-a","indexName":"idx-1"}` {
		t.Errorf("GetIndex body = %q", bodies[1])
	}

	if err := service.DeleteVectorIndex(ctx, "vectors-a", "idx-1"); err != nil {
		t.Fatalf("DeleteVectorIndex: %v", err)
	}
	if bodies[2] != `{"vectorBucketName":"vectors-a","indexName":"idx-1"}` {
		t.Errorf("DeleteIndex body = %q", bodies[2])
	}

	for _, request := range env.operationRequests() {
		if !strings.Contains(request.Authorization, "/us-east-1/s3vectors/aws4_request") {
			t.Errorf("%s Authorization %q does not carry the s3vectors scope", request.Path, request.Authorization)
		}
	}
}

func TestVectorIndexCreateMinimalAndDefaults(t *testing.T) {
	var body string
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body = lastRequestBody(r)
		writeVectorJSON(w, `{"indexArn":"`+testVectorIndexARN+`"}`)
	})
	service := env.service()
	ctx := context.Background()

	input := rustfs.CreateVectorIndexInput{
		VectorBucketName: "vectors-a",
		Name:             "idx-1",
		DataType:         "float32",
		Dimension:        3,
		DistanceMetric:   "euclidean",
		EncryptionConfiguration: &rustfs.VectorIndexEncryptionConfiguration{
			SSEType: "AES256",
		},
	}
	if _, err := service.CreateVectorIndex(ctx, input); err != nil {
		t.Fatalf("CreateVectorIndex: %v", err)
	}
	decoded := decodeVectorBody(t, body)
	if _, present := decoded["metadataConfiguration"]; present {
		t.Errorf("minimal CreateIndex must omit metadataConfiguration, got %s", body)
	}
	encryption := decoded["encryptionConfiguration"].(map[string]any)
	if encryption["sseType"] != "AES256" {
		t.Errorf("encryption sseType = %v", encryption["sseType"])
	}
	if _, present := encryption["kmsKeyArn"]; present {
		t.Errorf("encryption kmsKeyArn must be omitted when unset, got %v", encryption)
	}
	if decoded["distanceMetric"] != "euclidean" {
		t.Errorf("distanceMetric = %v", decoded["distanceMetric"])
	}
}

func TestVectorIndexResponseContractErrors(t *testing.T) {
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeVectorJSON(w, `{}`)
	})
	service := env.service()
	ctx := context.Background()

	if _, err := service.CreateVectorIndex(ctx, rustfs.CreateVectorIndexInput{
		VectorBucketName: "vectors-a", Name: "idx-1", DataType: "float32", Dimension: 1, DistanceMetric: "cosine",
	}); err == nil || !strings.Contains(err.Error(), "did not include indexArn") {
		t.Errorf("CreateVectorIndex empty response = %v", err)
	}
	if _, err := service.GetVectorIndex(ctx, "vectors-a", "idx-1"); err == nil ||
		!strings.Contains(err.Error(), "did not include index") {
		t.Errorf("GetVectorIndex empty response = %v", err)
	}
}

func TestVectorIndexListPagination(t *testing.T) {
	var bodies []string
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body := lastRequestBody(r)
		bodies = append(bodies, body)
		if strings.Contains(body, `"nextToken":"page-2"`) {
			writeVectorJSON(w, `{"indexes":[{"vectorBucketName":"vectors-a","indexName":"beta","indexArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/beta","creationTime":1700000100}]}`)
			return
		}
		writeVectorJSON(w, `{"indexes":[{"vectorBucketName":"vectors-a","indexName":"zeta","indexArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/zeta","creationTime":1700000000},{"vectorBucketName":"vectors-a","indexName":"alpha","indexArn":"arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/alpha","creationTime":1700000050}],"nextToken":"page-2"}`)
	})
	service := env.service()
	ctx := context.Background()

	first, err := service.ListVectorIndexes(ctx, "vectors-a", "", "pre")
	if err != nil {
		t.Fatalf("ListVectorIndexes first page: %v", err)
	}
	if first.NextToken != "page-2" || len(first.Indexes) != 2 {
		t.Fatalf("first page = %+v", first)
	}
	if first.Indexes[0].Name != "zeta" || first.Indexes[0].CreatedAt() != "2023-11-14T22:13:20Z" {
		t.Errorf("first index = %+v created %q", first.Indexes[0], first.Indexes[0].CreatedAt())
	}
	if first.Indexes[1].ARN != "arn:aws:s3vectors:us-east-1::bucket/vectors-a/index/alpha" {
		t.Errorf("index ARN = %q", first.Indexes[1].ARN)
	}

	second, err := service.ListVectorIndexes(ctx, "vectors-a", "page-2", "pre")
	if err != nil {
		t.Fatalf("ListVectorIndexes second page: %v", err)
	}
	if second.NextToken != "" || len(second.Indexes) != 1 || second.Indexes[0].Name != "beta" {
		t.Fatalf("second page = %+v", second)
	}
	firstBody := decodeVectorBody(t, bodies[0])
	if firstBody["vectorBucketName"] != "vectors-a" || firstBody["prefix"] != "pre" {
		t.Errorf("first page body = %v", firstBody)
	}
	if _, present := firstBody["nextToken"]; present {
		t.Errorf("first page must omit nextToken, got %v", firstBody)
	}
	secondBody := decodeVectorBody(t, bodies[1])
	if secondBody["nextToken"] != "page-2" || secondBody["prefix"] != "pre" {
		t.Errorf("second page body = %v", secondBody)
	}
}

func TestVectorIndexErrorsAndMissing(t *testing.T) {
	t.Run("missing index is a narrow NotFoundException", func(t *testing.T) {
		env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(vectorJSONError("NotFoundException", "Vector index does not exist")))
		})
		_, err := env.service().GetVectorIndex(context.Background(), "vectors-a", "missing")
		if err == nil || !rustfs.IsVectorNotFound(err) {
			t.Fatalf("GetVectorIndex missing = %v, want NotFoundException", err)
		}
		if err := env.service().DeleteVectorIndex(context.Background(), "vectors-a", "missing"); !rustfs.IsVectorNotFound(err) {
			t.Errorf("DeleteVectorIndex missing = %v, want NotFoundException", err)
		}
		if _, err := env.service().CreateVectorIndex(context.Background(), rustfs.CreateVectorIndexInput{
			VectorBucketName: "vectors-a", Name: "idx-1", DataType: "float32", Dimension: 0, DistanceMetric: "cosine",
		}); !rustfs.IsVectorNotFound(err) {
			t.Errorf("CreateVectorIndex error classification = %v", err)
		}
	})

	t.Run("validation field list and conflict are preserved", func(t *testing.T) {
		env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/DeleteIndex" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(vectorJSONError("ConflictException", "Vector Index changed")))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(vectorJSONError("ValidationException", "Value must be between 1 and 4096",
				map[string]string{"path": "dimension", "message": "Value must be between 1 and 4096"})))
		})
		service := env.service()
		ctx := context.Background()
		_, err := service.CreateVectorIndex(ctx, rustfs.CreateVectorIndexInput{
			VectorBucketName: "vectors-a", Name: "idx-1", DataType: "float32", Dimension: 5000, DistanceMetric: "cosine",
		})
		if err == nil || !rustfs.IsServiceErrorCode(err, "ValidationException") {
			t.Fatalf("expected ValidationException, got %v", err)
		}
		if !strings.Contains(err.Error(), `"path":"dimension"`) {
			t.Errorf("ValidationException %q lost the fieldList", err)
		}
		if err := service.DeleteVectorIndex(ctx, "vectors-a", "idx-1"); err == nil ||
			!rustfs.IsServiceErrorCode(err, "ConflictException") || !strings.Contains(err.Error(), "Vector Index changed") {
			t.Errorf("DeleteIndex conflict = %v", err)
		}
		if _, err := service.GetVectorIndex(ctx, "vectors-a", "idx-1"); err == nil ||
			!rustfs.IsServiceErrorCode(err, "ValidationException") {
			t.Errorf("GetIndex error = %v", err)
		}
		if _, err := service.ListVectorIndexes(ctx, "vectors-a", "", ""); err == nil ||
			!rustfs.IsServiceErrorCode(err, "ValidationException") {
			t.Errorf("ListIndexes error = %v", err)
		}
	})
}

func TestVectorIndexVersionGate(t *testing.T) {
	env := newVectorTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("operation request must not be sent to a 1.0.7 server: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})
	env.version = "refs/tags/1.0.7"
	service := env.service()
	ctx := context.Background()

	calls := map[string]func() error{
		"CreateVectorIndex": func() error {
			_, err := service.CreateVectorIndex(ctx, rustfs.CreateVectorIndexInput{
				VectorBucketName: "vectors-a", Name: "idx-1", DataType: "float32", Dimension: 1, DistanceMetric: "cosine",
			})
			return err
		},
		"GetVectorIndex": func() error {
			_, err := service.GetVectorIndex(ctx, "vectors-a", "idx-1")
			return err
		},
		"DeleteVectorIndex": func() error {
			return service.DeleteVectorIndex(ctx, "vectors-a", "idx-1")
		},
		"ListVectorIndexes": func() error {
			_, err := service.ListVectorIndexes(ctx, "vectors-a", "", "")
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call()
			if err == nil {
				t.Fatal("expected a version-aware error")
			}
			var unsupported *rustfs.UnsupportedFeatureError
			if !errors.As(err, &unsupported) {
				t.Fatalf("expected *UnsupportedFeatureError, got %T: %v", err, err)
			}
			if unsupported.Feature != rustfs.FeatureS3VectorsIndex {
				t.Errorf("feature = %q, want %q", unsupported.Feature, rustfs.FeatureS3VectorsIndex)
			}
			if unsupported.Route != "POST /CreateIndex" {
				t.Errorf("route = %q", unsupported.Route)
			}
			if unsupported.MinVersion == nil || unsupported.MinVersion.String() != "1.1.0" {
				t.Errorf("minimum version = %v", unsupported.MinVersion)
			}
			if unsupported.ServerVersion != "1.0.7" {
				t.Errorf("server version = %q", unsupported.ServerVersion)
			}
		})
	}
	if len(env.operationRequests()) != 0 {
		t.Errorf("gated index calls sent operation requests: %+v", env.operationRequests())
	}
}

func TestVectorIndexZeroValueServiceClientRejected(t *testing.T) {
	var service rustfs.ServiceClient
	ctx := context.Background()
	calls := map[string]func() error{
		"CreateVectorIndex": func() error {
			_, err := service.CreateVectorIndex(ctx, rustfs.CreateVectorIndexInput{})
			return err
		},
		"GetVectorIndex": func() error {
			_, err := service.GetVectorIndex(ctx, "b", "i")
			return err
		},
		"DeleteVectorIndex": func() error {
			return service.DeleteVectorIndex(ctx, "b", "i")
		},
		"ListVectorIndexes": func() error {
			_, err := service.ListVectorIndexes(ctx, "b", "", "")
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call()
			if err == nil || !strings.Contains(err.Error(), "ServiceClient was not built with RustfsAdmin.ForService") {
				t.Errorf("zero ServiceClient %s error = %v", name, err)
			}
		})
	}
}
