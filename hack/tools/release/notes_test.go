//go:build tools
// +build tools

/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	"github.com/google/go-github/github"
)

func TestOnlyRootGoModuleFiles(t *testing.T) {
	tests := []struct {
		name  string
		files []string
		want  bool
	}{
		{
			name:  "root module bump",
			files: []string{"go.mod", "go.sum"},
			want:  true,
		},
		{
			name:  "test module bump",
			files: []string{"test/go.mod", "test/go.sum"},
			want:  false,
		},
		{
			name:  "hack/tools module bump",
			files: []string{"hack/tools/go.mod", "hack/tools/go.sum"},
			want:  false,
		},
		{
			name:  "hack/fake-apiserver module bump",
			files: []string{"hack/fake-apiserver/go.mod", "hack/fake-apiserver/go.sum"},
			want:  false,
		},
		{
			name:  "bump across the root and other modules",
			files: []string{"go.mod", "go.sum", "api/go.mod", "test/go.mod", "test/go.sum"},
			want:  false,
		},
		{
			name:  "go version bump also touches the Makefile",
			files: []string{"Makefile", "go.mod", "hack/tools/go.mod"},
			want:  false,
		},
		{
			name:  "github actions bump",
			files: []string{".github/workflows/pull-request.yaml"},
			want:  false,
		},
		{
			name:  "base image bump",
			files: []string{"Dockerfile"},
			want:  false,
		},
		{
			name:  "no files",
			files: nil,
			want:  false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := onlyRootGoModuleFiles(tc.files); got != tc.want {
				t.Errorf("onlyRootGoModuleFiles(%v) = %v, want %v", tc.files, got, tc.want)
			}
		})
	}
}

func TestListPRFilesFollowsPages(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/"+repoOwner+"/"+repoName+"/pulls/42/files" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("page") == "2" {
			fmt.Fprint(w, `[{"filename":"Makefile"}]`)
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=2>; rel="next"`, server.URL, r.URL.Path))
		fmt.Fprint(w, `[{"filename":"go.mod"},{"filename":"go.sum"}]`)
	}))
	defer server.Close()

	client := github.NewClient(nil)
	baseURL, err := url.Parse(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	client.BaseURL = baseURL

	files, err := listPRFiles(context.Background(), client, 42)
	if err != nil {
		t.Fatalf("listPRFiles() error = %v", err)
	}
	want := []string{"go.mod", "go.sum", "Makefile"}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("listPRFiles() = %v, want %v", files, want)
	}
	if onlyRootGoModuleFiles(files) {
		t.Errorf("a PR that also changes the Makefile must not be treated as a Go module bump")
	}
}
