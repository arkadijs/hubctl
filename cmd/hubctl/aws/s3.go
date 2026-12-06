// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package aws

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

var (
	bucketRegion = make(map[string]string)
	regionS3     = make(map[string]*awss3.Client)
)

func awsBucketS3(bucket string) (*awss3.Client, error) {
	region, err := awsBucketRegion(bucket)
	if err != nil {
		return nil, err
	}
	return awsS3(region)
}

func awsBucketRegion(bucket string) (string, error) {
	if region, exist := bucketRegion[bucket]; exist {
		return region, nil
	}
	s3, err := awsS3(config.AwsRegion)
	if err != nil {
		return "", err
	}
	location, err := s3.GetBucketLocation(
		context.Background(),
		&awss3.GetBucketLocationInput{
			Bucket: &bucket,
		})
	if err != nil {
		return "", fmt.Errorf("Unable to determine AWS bucket `%s` region: %v", bucket, err)
	}
	region := "us-east-1"
	if location.LocationConstraint != "" {
		region = string(location.LocationConstraint)
	}
	if config.Debug {
		log.Printf("S3 bucket `%s` region is %s", bucket, region)
	}
	bucketRegion[bucket] = region
	return region, nil
}

func awsS3(region string) (*awss3.Client, error) {
	if client, exist := regionS3[region]; exist {
		return client, nil
	}
	cfg, err := cachedConfig(region, "S3")
	if err != nil {
		return nil, err
	}
	client := awss3.NewFromConfig(cfg)
	regionS3[region] = client
	return client, nil
}

// s3Key is the object key for the path of an `s3://bucket/path` URL: the path without exactly one
// leading slash. Earlier versions (and the `hub` CLI) used the URL path as the key verbatim, so
// `s3://bucket/dir/hub.state` was stored under the key `/dir/hub.state`, which AWS tools address as
// `s3://bucket//dir/hub.state`. Such objects are still found, see legacyKey.
func s3Key(urlPath string) string {
	return strings.TrimPrefix(urlPath, "/")
}

// legacyKey is the key earlier versions used for the normalized key.
func legacyKey(key string) string {
	return "/" + key
}

var (
	legacyWarnedMu sync.Mutex
	legacyWarned   = make(map[string]bool)
	// legacyMirror caches per s3 path whether an object exists under the legacy key (and so must be
	// migrated on write)
	legacyMirror = make(map[string]bool)
)

func resetLegacyWarnings() {
	legacyWarnedMu.Lock()
	defer legacyWarnedMu.Unlock()
	legacyWarned = make(map[string]bool)
	legacyMirror = make(map[string]bool)
}

// legacyObjectExists reports (and caches for the process lifetime) whether an object is present
// under the legacy key of s3path; WriteS3 migrates it away.
func legacyObjectExists(s3 *awss3.Client, s3path, bucket, key string) bool {
	legacyWarnedMu.Lock()
	known, cached := legacyMirror[s3path]
	legacyWarnedMu.Unlock()
	if cached {
		return known
	}
	_, _, err := headS3(s3, bucket, legacyKey(key))
	exists := err == nil
	legacyWarnedMu.Lock()
	legacyMirror[s3path] = exists
	legacyWarnedMu.Unlock()
	return exists
}

func putS3(s3 *awss3.Client, bucket, key string, body []byte) error {
	_, err := s3.PutObject(
		context.Background(),
		&awss3.PutObjectInput{
			Body:   bytes.NewReader(body),
			Bucket: &bucket,
			Key:    &key,
		})
	return err
}

func deleteS3(s3 *awss3.Client, bucket, key string) error {
	_, err := s3.DeleteObject(context.Background(), &awss3.DeleteObjectInput{Bucket: &bucket, Key: &key})
	return err
}

func warnLegacyKey(s3path, bucket, key string) {
	legacyWarnedMu.Lock()
	done := legacyWarned[s3path]
	legacyWarned[s3path] = true
	legacyWarnedMu.Unlock()
	if done {
		return
	}
	util.Warn("S3 object `%s` was found under the legacy key `%s` (leading slash); hubctl now uses the key `%s`. "+
		"The next write creates the normalized object and removes the legacy one; "+
		"older hub / hubctl versions will no longer find it", s3path, legacyKey(key), key)
}

func s3Location(s3path string) (bucket, key string, err error) {
	location, err := url.Parse(s3path)
	if err != nil {
		return "", "", err
	}
	key = s3Key(location.Path)
	if location.Host == "" || key == "" {
		return "", "", fmt.Errorf("S3 path `%s` must be s3://bucket/object/key", s3path)
	}
	return location.Host, key, nil
}

func headS3(s3 *awss3.Client, bucket, key string) (int64, time.Time, error) {
	head, err := s3.HeadObject(
		context.Background(),
		&awss3.HeadObjectInput{
			Bucket: &bucket,
			Key:    &key,
		})
	if err != nil {
		return 0, time.Time{}, err
	}
	var size int64
	if head.ContentLength != nil {
		size = *head.ContentLength
	}
	var modTime time.Time
	if head.LastModified != nil {
		modTime = *head.LastModified
	}
	return size, modTime, nil
}

func StatS3(s3path string) (int64, time.Time, error) {
	bucket, key, err := s3Location(s3path)
	if err != nil {
		return 0, time.Time{}, err
	}
	s3, err := awsBucketS3(bucket)
	if err != nil {
		return 0, time.Time{}, err
	}
	size, modTime, err := headS3(s3, bucket, key)
	if err != nil && IsNotFound(err) {
		var errLegacy error
		size, modTime, errLegacy = headS3(s3, bucket, legacyKey(key))
		if errLegacy == nil {
			warnLegacyKey(s3path, bucket, key)
			return size, modTime, nil
		}
	}
	if err != nil {
		if IsNotFound(err) {
			return 0, time.Time{}, os.ErrNotExist
		}
		return 0, time.Time{}, fmt.Errorf("Failed to HEAD S3 object `%s`: %v\n\t%s", s3path, err, optionsHelp)
	}
	return size, modTime, nil
}

func getS3(s3 *awss3.Client, bucket, key string) ([]byte, error) {
	obj, err := s3.GetObject(
		context.Background(),
		&awss3.GetObjectInput{
			Bucket: &bucket,
			Key:    &key,
		})
	if err != nil {
		return nil, err
	}
	defer obj.Body.Close()
	return io.ReadAll(obj.Body)
}

func ReadS3(s3path string) ([]byte, error) {
	bucket, key, err := s3Location(s3path)
	if err != nil {
		return nil, err
	}
	s3, err := awsBucketS3(bucket)
	if err != nil {
		return nil, err
	}
	data, err := getS3(s3, bucket, key)
	if err != nil && IsNotFound(err) {
		if legacyData, errLegacy := getS3(s3, bucket, legacyKey(key)); errLegacy == nil {
			warnLegacyKey(s3path, bucket, key)
			legacyWarnedMu.Lock()
			legacyMirror[s3path] = true
			legacyWarnedMu.Unlock()
			return legacyData, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("Failed to GET S3 object `%s`: %v\n\t%s", s3path, err, optionsHelp)
	}
	return data, nil
}

// WriteS3 stores body under the normalized key. If the object still exists under the legacy key (a
// stack created by an earlier version) it is deleted after the normalized write succeeded - the
// state is migrated, not duplicated, so a stale copy can never be picked up. Older hub / hubctl
// versions no longer find the state afterwards (a warning says so). A failed delete (for example no
// s3:DeleteObject permission) is only a warning; the normalized object wins on read anyway.
func WriteS3(s3path string, body []byte) error {
	bucket, key, err := s3Location(s3path)
	if err != nil {
		return err
	}
	s3, err := awsBucketS3(bucket)
	if err != nil {
		return err
	}
	if err := putS3(s3, bucket, key, body); err != nil {
		return fmt.Errorf("Failed to PUT S3 object `%s`: %v\n\t%s", s3path, err, optionsHelp)
	}
	if legacyObjectExists(s3, s3path, bucket, key) {
		if err := deleteS3(s3, bucket, legacyKey(key)); err != nil {
			util.Warn("S3 object `%s` was migrated to the key `%s`, but the legacy object `%s` could not be removed: %v. "+
				"Remove it manually: aws s3 rm \"s3://%s/%s\"", s3path, key, legacyKey(key), err, bucket, legacyKey(key))
		} else {
			legacyWarnedMu.Lock()
			legacyMirror[s3path] = false
			legacyWarnedMu.Unlock()
			util.Warn("S3 state `%s` migrated from the legacy key `%s` to `%s` and the legacy object was removed; "+
				"older hub / hubctl versions will no longer find it", s3path, legacyKey(key), key)
		}
	}
	return nil
}
