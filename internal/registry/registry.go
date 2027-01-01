// Package registry deletes images through the registry's HTTP API.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client talks to one registry with a user name and password.
type Client struct {
	Base               *url.URL
	Username, Password string
}

// A redirect would be to storage or a login page; neither deletes anything.
var client = &http.Client{
	Timeout:       15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

var manifestTypes = []string{
	"application/vnd.oci.image.manifest.v1+json", "application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json", "application/vnd.docker.distribution.manifest.list.v2+json",
}

var errMissing = errors.New("not found")

func (c *Client) do(ctx context.Context, method, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.Base.String(), "/")+"/v2/"+path, nil)
	if err != nil {
		return nil, err
	}
	if c.Username != "" {
		req.SetBasicAuth(c.Username, c.Password)
	}
	req.Header["Accept"] = manifestTypes
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	switch res.StatusCode {
	case http.StatusOK, http.StatusAccepted:
		return res, nil
	}
	res.Body.Close()
	switch res.StatusCode {
	case http.StatusNotFound:
		return nil, errMissing
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errors.New("the registry refused the user name and password")
	case http.StatusMethodNotAllowed:
		return nil, errors.New("the registry does not allow deleting images")
	}
	return nil, fmt.Errorf("the registry answered %s", res.Status)
}

// Delete removes an image and every tag on it. One that is already gone is fine.
func (c *Client) Delete(ctx context.Context, repository, digest string) error {
	res, err := c.do(ctx, http.MethodDelete, repository+"/manifests/"+digest)
	if errors.Is(err, errMissing) {
		return nil
	}
	if err == nil {
		res.Body.Close()
	}
	return err
}

// DeleteAll removes every tagged image of a repository.
func (c *Client) DeleteAll(ctx context.Context, repository string) error {
	res, err := c.do(ctx, http.MethodGet, repository+"/tags/list")
	if errors.Is(err, errMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var list struct{ Tags []string }
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&list); err != nil {
		return fmt.Errorf("the registry's list of tags: %w", err)
	}
	for _, tag := range list.Tags {
		res, err := c.do(ctx, http.MethodHead, repository+"/manifests/"+tag)
		if errors.Is(err, errMissing) { // shared an image with a tag that was just deleted
			continue
		}
		if err != nil {
			return err
		}
		res.Body.Close()
		digest := res.Header.Get("Docker-Content-Digest")
		if digest == "" {
			return errors.New("the registry did not say which image a tag is for")
		}
		if err := c.Delete(ctx, repository, digest); err != nil {
			return err
		}
	}
	return nil
}
