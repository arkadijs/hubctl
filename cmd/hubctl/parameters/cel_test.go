// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package parameters

import "testing"

func TestCelEval(t *testing.T) {
	kv := map[string]interface{}{
		"global.env":                               "prod",
		parameterQualifiedName("app.port", "compA"): "8080",
		OutputQualifiedName("db.host", "dbComp"):   "db.internal",
	}

	got, err := CelEval(`global.env == "prod" ? "production" : "staging"`, "", nil, kv)
	if err != nil {
		t.Fatalf("CelEval returned error: %v", err)
	}
	if got != "production" {
		t.Errorf("CelEval = %q, want production", got)
	}

	got, err = CelEval(`app.port + ":" + db.host`, "compA", []string{"dbComp"}, kv)
	if err != nil {
		t.Fatalf("CelEval component-scoped returned error: %v", err)
	}
	if got != "8080:db.internal" {
		t.Errorf("CelEval component-scoped = %q, want 8080:db.internal", got)
	}
}
