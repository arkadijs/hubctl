// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package storage

import (
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/arkadijs/hubctl/cmd/hubctl/aws"
	"github.com/arkadijs/hubctl/cmd/hubctl/azure"
	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/crypto"
	"github.com/arkadijs/hubctl/cmd/hubctl/gcp"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

func Write(data []byte, files *Files) (bool, []error) {
	// When encryption is on (--encrypted=true, or if-key-set with a key configured):
	// - remote files (s3/gs/az) of any kind are written encrypted;
	// - local *state* files are written encrypted too (they hold secrets). Other local
	//   artifacts (hub.yaml.elaborate, bundles) stay plain/gzip as external tools read them.
	// Readers detect the marker and decrypt transparently, so legacy plain/gzip local
	// files remain readable.
	encrypt := false
	if config.Encrypted {
		for _, file := range files.Files {
			if util.Contains(remoteStorageSchemes, file.Kind) || (file.Kind == "fs" && files.Kind == "state") {
				encrypt = true
				break
			}
		}
	}

	var compressedData []byte
	if config.Compressed || encrypt {
		var err error
		compressedData, err = util.Gzip(data)
		if err != nil {
			return false, []error{fmt.Errorf("Unable to gzip: %v", err)}
		}
		if config.Compressed {
			data = compressedData
		}
	}

	encryptedData := data
	if encrypt {
		var err error
		encryptedData, err = crypto.Encrypt(compressedData)
		if err != nil {
			return false, []error{fmt.Errorf("Unable to encrypt: %v", err)}
		}
	}

	var errs []error
	written := false
	for _, file := range files.Files {
		nErrs := len(errs)
		switch file.Kind {
		case "s3":
			err := aws.WriteS3(file.Path, encryptedData)
			if err != nil {
				msg := fmt.Sprintf("Unable to write `%s` %s file: %v", file.Path, files.Kind, err)
				if aws.IsSlowDown(err) && (len(files.Files) > 1 || config.Force) {
					util.Warn("%s", msg)
				} else {
					errs = append(errs, errors.New(msg))
				}
			}

		case "gs":
			err := gcp.WriteGCS(file.Path, encryptedData)
			if err != nil {
				msg := fmt.Sprintf("Unable to write `%s` %s file: %v", file.Path, files.Kind, err)
				errs = append(errs, errors.New(msg))
			}

		case "az":
			err := azure.WriteStorageBlob(file.Path, encryptedData)
			if err != nil {
				msg := fmt.Sprintf("Unable to write `%s` %s file: %v", file.Path, files.Kind, err)
				errs = append(errs, errors.New(msg))
			}

		case "fs":
			out, err := os.Create(file.Path)
			if err != nil {
				err = fmt.Errorf("Unable to open `%s` %s file for write: %v", file.Path, files.Kind, err)
				errs = append(errs, err)
				continue
			}
			localData := data
			if encrypt && files.Kind == "state" {
				localData = encryptedData
			}
			wrote, err := out.Write(localData)
			err2 := out.Close()
			if err != nil || wrote != len(localData) || err2 != nil {
				if err == nil && err2 != nil {
					err = err2
				}
				err = fmt.Errorf("Unable to write `%s` %s file (wrote %d out of %d bytes): %s",
					file.Path, files.Kind, wrote, len(localData), util.Errors2(err))
				errs = append(errs, err)
			}
		}

		if len(errs) == nErrs {
			if config.Verbose {
				log.Printf("Wrote %s `%s`", files.Kind, file.Path)
			}
			written = true
		}
	}

	return written, errs
}
