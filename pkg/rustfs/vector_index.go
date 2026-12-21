// Copyright (c) 2026 The terraform-provider-rustfs contributors
// SPDX-License-Identifier: Apache-2.0

package rustfs

import (
	"context"
	"errors"
)

func init() {
	registerFeature(FeatureS3VectorsIndex, featureSpec{
		route: "POST /CreateIndex",
		// S3 Vectors indexes and their create/read/list/delete operations first
		// ship in RustFS 1.1.0.
		minVersion: &Version{Major: 1, Minor: 1, Patch: 0, Raw: "1.1.0"},
	})
}

// VectorTextSearchConfiguration is one searchable metadata field reported on an
// index. Language is the analyzer language; Status is assigned by the server
// ("ACTIVE" or "BUILDING") and must not be sent in CreateIndex.
type VectorTextSearchConfiguration struct {
	MetadataKey string `json:"metadataKey"`
	Language    string `json:"language,omitempty"`
	Status      string `json:"status,omitempty"`
}

// VectorIndexMetadataConfiguration is the metadata configuration accepted by
// CreateIndex and reported by GetIndex. NonFilterableMetadataKeys is limited to
// 10 unique keys; TextSearchConfigurations is limited to 10 fields.
type VectorIndexMetadataConfiguration struct {
	NonFilterableMetadataKeys []string                        `json:"nonFilterableMetadataKeys,omitempty"`
	TextSearchConfigurations  []VectorTextSearchConfiguration `json:"textSearchConfigurations,omitempty"`
}

// VectorIndexEncryptionConfiguration is the server-side encryption setting of
// an index. SSEType is "AES256" (default when the block is present without an
// sseType) or "aws:kms"; aws:kms requires KMSKeyARN.
type VectorIndexEncryptionConfiguration struct {
	SSEType   string `json:"sseType,omitempty"`
	KMSKeyARN string `json:"kmsKeyArn,omitempty"`
}

// VectorIndex is the index state RustFS reports from GetIndex. CreationTime is
// the wire creationTime in epoch seconds. RustFS 1.1.0 reports indexMode
// (ENHANCED/CLASSIC) and no status member.
type VectorIndex struct {
	VectorBucketName        string                              `json:"vectorBucketName"`
	Name                    string                              `json:"indexName"`
	ARN                     string                              `json:"indexArn"`
	CreationTime            float64                             `json:"creationTime"`
	DataType                string                              `json:"dataType"`
	Dimension               int64                               `json:"dimension"`
	DistanceMetric          string                              `json:"distanceMetric"`
	MetadataConfiguration   *VectorIndexMetadataConfiguration   `json:"metadataConfiguration,omitempty"`
	EncryptionConfiguration *VectorIndexEncryptionConfiguration `json:"encryptionConfiguration,omitempty"`
	IndexMode               string                              `json:"indexMode,omitempty"`
}

// CreatedAt formats the index creation time as UTC RFC3339.
func (i VectorIndex) CreatedAt() string {
	return FormatVectorCreationTime(i.CreationTime)
}

// VectorIndexSummary is one entry of ListIndexes.
type VectorIndexSummary struct {
	VectorBucketName string  `json:"vectorBucketName"`
	Name             string  `json:"indexName"`
	ARN              string  `json:"indexArn"`
	CreationTime     float64 `json:"creationTime"`
}

// CreatedAt formats the summary creation time as UTC RFC3339.
func (i VectorIndexSummary) CreatedAt() string {
	return FormatVectorCreationTime(i.CreationTime)
}

// VectorIndexList is one page of ListIndexes.
type VectorIndexList struct {
	Indexes   []VectorIndexSummary `json:"indexes"`
	NextToken string               `json:"nextToken,omitempty"`
}

// CreateVectorIndexInput is the configuration CreateIndex takes. CreateIndex
// has no in-place update path in this provider: every field is fixed for the
// lifetime of the index.
type CreateVectorIndexInput struct {
	VectorBucketName        string
	Name                    string
	DataType                string
	Dimension               int64
	DistanceMetric          string
	MetadataConfiguration   *VectorIndexMetadataConfiguration
	EncryptionConfiguration *VectorIndexEncryptionConfiguration
}

type createVectorIndexRequest struct {
	VectorBucketName        string                              `json:"vectorBucketName"`
	IndexName               string                              `json:"indexName"`
	DataType                string                              `json:"dataType"`
	Dimension               int64                               `json:"dimension"`
	DistanceMetric          string                              `json:"distanceMetric"`
	MetadataConfiguration   *VectorIndexMetadataConfiguration   `json:"metadataConfiguration,omitempty"`
	EncryptionConfiguration *VectorIndexEncryptionConfiguration `json:"encryptionConfiguration,omitempty"`
}

type vectorIndexSelector struct {
	VectorBucketName string `json:"vectorBucketName"`
	IndexName        string `json:"indexName"`
}

// CreateVectorIndex creates an index (POST /CreateIndex) and returns the
// created index with its ARN. RustFS creates an ENHANCED index; the response
// carries only indexArn, so callers that need the reported fields call
// GetVectorIndex afterwards.
func (c ServiceClient) CreateVectorIndex(ctx context.Context, input CreateVectorIndexInput) (VectorIndex, error) {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3VectorsIndex); err != nil {
		return VectorIndex{}, err
	}

	request := createVectorIndexRequest{
		VectorBucketName:        input.VectorBucketName,
		IndexName:               input.Name,
		DataType:                input.DataType,
		Dimension:               input.Dimension,
		DistanceMetric:          input.DistanceMetric,
		MetadataConfiguration:   input.MetadataConfiguration,
		EncryptionConfiguration: input.EncryptionConfiguration,
	}
	var response struct {
		IndexARN string `json:"indexArn"`
	}
	if err := c.PostJSON(ctx, "CreateIndex", nil, request, &response); err != nil {
		return VectorIndex{}, err
	}
	if response.IndexARN == "" {
		return VectorIndex{}, errors.New("CreateIndex response did not include indexArn")
	}
	return VectorIndex{
		VectorBucketName:        input.VectorBucketName,
		Name:                    input.Name,
		ARN:                     response.IndexARN,
		DataType:                input.DataType,
		Dimension:               input.Dimension,
		DistanceMetric:          input.DistanceMetric,
		MetadataConfiguration:   input.MetadataConfiguration,
		EncryptionConfiguration: input.EncryptionConfiguration,
	}, nil
}

// GetVectorIndex reads one index (POST /GetIndex).
func (c ServiceClient) GetVectorIndex(ctx context.Context, bucketName, indexName string) (VectorIndex, error) {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3VectorsIndex); err != nil {
		return VectorIndex{}, err
	}

	request := vectorIndexSelector{VectorBucketName: bucketName, IndexName: indexName}
	var response struct {
		Index VectorIndex `json:"index"`
	}
	if err := c.PostJSON(ctx, "GetIndex", nil, request, &response); err != nil {
		return VectorIndex{}, err
	}
	if response.Index.Name == "" {
		return VectorIndex{}, errors.New("GetIndex response did not include index")
	}
	return response.Index, nil
}

// DeleteVectorIndex deletes one index (POST /DeleteIndex). A missing index is
// reported as NotFoundException.
func (c ServiceClient) DeleteVectorIndex(ctx context.Context, bucketName, indexName string) error {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3VectorsIndex); err != nil {
		return err
	}

	request := vectorIndexSelector{VectorBucketName: bucketName, IndexName: indexName}
	return c.PostJSON(ctx, "DeleteIndex", nil, request, nil)
}

// ListVectorIndexes reads one page of indexes in one bucket (POST
// /ListIndexes). Pass an empty nextToken for the first page. prefix narrows the
// listing to index names that start with it when non-empty.
func (c ServiceClient) ListVectorIndexes(ctx context.Context, bucketName, nextToken, prefix string) (VectorIndexList, error) {
	if err := c.checkVectorServiceFeature(ctx, FeatureS3VectorsIndex); err != nil {
		return VectorIndexList{}, err
	}

	request := struct {
		VectorBucketName string `json:"vectorBucketName"`
		NextToken        string `json:"nextToken,omitempty"`
		Prefix           string `json:"prefix,omitempty"`
	}{VectorBucketName: bucketName, NextToken: nextToken, Prefix: prefix}
	var response VectorIndexList
	if err := c.PostJSON(ctx, "ListIndexes", nil, request, &response); err != nil {
		return VectorIndexList{}, err
	}
	return response, nil
}
