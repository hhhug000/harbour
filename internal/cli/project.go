package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

type project struct {
	ID         string
	Name       string
	Subdomain  string
	URL        string
	SourceType string
	GitBranch  *string
	AutoDeploy bool
	Deleting   bool
	Last       *struct{ Status string }
}

func projectPath(id string) string { return "/apps/" + url.PathEscape(id) }

// current returns the project this folder is linked to.
func (a *app) current() (*client, *link, project, error) {
	var p project
	l, err := findLink()
	if err != nil {
		return nil, nil, p, err
	}
	if l == nil {
		return nil, nil, p, errors.New("this folder is not a Harbour project yet; run harbour deploy, or harbour link to use one that exists")
	}
	api, err := signedIn(l.URL)
	if err != nil {
		return nil, nil, p, err
	}
	err = api.call(a.ctx, "GET", projectPath(l.Project), nil, &p)
	if hasStatus(err, 404) {
		err = fmt.Errorf("the project of this folder was deleted, or you may not see it; run harbour link to choose another, or delete %s to start over",
			filepath.Join(l.dir, linkFile))
	}
	return api, l, p, err
}

func (a *app) open() error {
	_, _, p, err := a.current()
	if err != nil {
		return err
	}
	fmt.Fprintln(a.out, p.URL)
	browse(p.URL)
	return nil
}

func (a *app) projects() error {
	api, err := signedIn("")
	if err != nil {
		return err
	}
	var list []project
	if err := api.call(a.ctx, "GET", "/apps", nil, &list); err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintln(a.err, "No projects yet. Go to a folder and run: harbour deploy")
		return nil
	}
	w := tabwriter.NewWriter(a.out, 0, 0, 3, ' ', 0)
	for _, p := range list {
		status := "not deployed"
		if p.Deleting {
			status = "deleting"
		} else if p.Last != nil {
			status = strings.ReplaceAll(p.Last.Status, "_", " ")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", p.Name, p.URL, status)
	}
	return w.Flush()
}

func (a *app) link(want string) error {
	api, err := signedIn("")
	if err != nil {
		return err
	}
	var list []project
	if err := api.call(a.ctx, "GET", "/apps", nil, &list); err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(p project) bool { return p.Deleting })
	if len(list) == 0 {
		return errors.New("you have no projects yet; harbour deploy creates one")
	}
	if want == "" {
		if !a.ask {
			return errors.New("say which project: harbour link <project>")
		}
		for _, p := range list {
			fmt.Fprintf(a.err, "  %-24s %s\n", p.Name, p.URL)
		}
		if want, err = a.question("Project", ""); err != nil {
			return err
		}
	}
	var found []project
	for _, p := range list {
		if p.Subdomain == strings.ToLower(want) { // unique
			found = []project{p}
			break
		}
		if strings.EqualFold(p.Name, want) {
			found = append(found, p)
		}
	}
	if len(found) == 0 {
		return fmt.Errorf("you have no project called %q (see: harbour projects)", want)
	}
	if len(found) > 1 {
		return fmt.Errorf("several projects are called %q; use the first part of the address instead", want)
	}
	here, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := (link{URL: api.url, Project: found[0].ID, dir: here}).save(); err != nil {
		return err
	}
	fmt.Fprintf(a.err, "This folder is now %s. Run harbour deploy to deploy it.\n", found[0].Name)
	return nil
}

type deployOptions struct {
	name, address string
	detach        bool
}

// slug turns a folder's or project's name into the first part of an address.
func slug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	s := b.String()
	return strings.Trim(s[:min(len(s), 63)], "-")
}

// create makes a project for the current folder.
func (a *app) create(api *client, o deployOptions) (*link, error) {
	here, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if o.name == "" && !a.ask {
		return nil, errors.New("this folder is not a Harbour project yet; name it with --name, or run harbour link")
	}
	var zone struct{ Zone string }
	if err := api.call(a.ctx, "GET", "/zone", nil, &zone); err != nil {
		return nil, err
	}
	asking := o.name == ""
	if asking {
		fmt.Fprintf(a.err, "%s is a new project.\n", here)
		if o.name, err = a.question("Name", filepath.Base(here)); err != nil {
			return nil, err
		}
	}
	address := o.address
	if address == "" {
		address = slug(o.name)
	}
	check := func(name string) (problem, suggestion string, err error) {
		if name == "" {
			return "choose an address with letters or digits", "", nil
		}
		var v struct{ Problem, Suggestion string }
		err = api.call(a.ctx, "GET", "/names/"+url.PathEscape(name), nil, &v)
		return v.Problem, v.Suggestion, err
	}
	problem, suggestion, err := check(address)
	if err != nil {
		return nil, err
	}
	if problem != "" && !asking {
		if suggestion != "" {
			problem += "; free: --address " + suggestion
		}
		return nil, errors.New(problem)
	}
	for asking && (o.address == "" || problem != "") {
		if problem != "" {
			fmt.Fprintf(a.err, "  %s\n", problem)
			address = suggestion
		}
		if address, err = a.question("Address, before ."+zone.Zone, address); err != nil {
			return nil, err
		}
		address = strings.TrimSuffix(strings.ToLower(address), "."+zone.Zone)
		if problem, suggestion, err = check(address); err != nil {
			return nil, err
		}
		if problem == "" {
			break
		}
	}
	var created struct{ ID string }
	if err := api.call(a.ctx, "POST", "/apps", map[string]any{
		"name": o.name, "subdomain": address, "sourceType": "zip", "autoDeploy": true, "multiServer": true,
	}, &created); err != nil {
		return nil, err
	}
	l := &link{URL: api.url, Project: created.ID, dir: here}
	return l, l.save()
}

func (a *app) deploy(o deployOptions) error {
	l, err := findLink()
	if err != nil {
		return err
	}
	if l == nil {
		api, err := signedIn("")
		if err != nil {
			return err
		}
		if l, err = a.create(api, o); err != nil {
			return err
		}
	} else if o.name != "" || o.address != "" {
		return errors.New("this folder is a project already; change its name or address in the dashboard")
	}
	api, l, p, err := a.current()
	if err != nil {
		return err
	}
	if p.Deleting {
		return fmt.Errorf("%s is being deleted", p.Name)
	}
	fmt.Fprintf(a.err, "Deploying %s as %s\n", l.dir, p.Name)
	if p.SourceType != "zip" && p.AutoDeploy {
		fmt.Fprintln(a.err, "Note: this project also deploys from its repository. The next push there replaces what you deploy now.")
	}
	id, err := a.upload(api, l, p)
	if err != nil {
		return err
	}
	if o.detach {
		fmt.Fprintf(a.err, "Started. Follow it at %s/projects/%s/deployments/%s\n", api.url, p.ID, id)
		return nil
	}
	return a.follow(api, p, id)
}

func (a *app) upload(api *client, l *link, p project) (string, error) {
	files, err := listFiles(a.ctx, l.dir)
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", errors.New("there are no files here to deploy")
	}
	tmp, err := os.CreateTemp("", "harbour-*.zip")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	skipped, err := pack(tmp, l.dir, files)
	if err != nil {
		return "", fmt.Errorf("cannot pack the files: %w", err)
	}
	for _, name := range skipped {
		fmt.Fprintf(a.err, "Left out %s: it is not a file in this folder\n", name)
	}
	if _, err := os.Stat(filepath.Join(l.dir, ".env")); err == nil && !slices.Contains(files, ".env") {
		fmt.Fprintf(a.err, "Left out .env. Set its variables at %s/projects/%s/variables\n", api.url, p.ID)
	}
	size, err := tmp.Seek(0, io.SeekEnd)
	if err != nil {
		return "", err
	}
	var zone struct{ MaxUploadMb int64 }
	if err := api.call(a.ctx, "GET", "/zone", nil, &zone); err != nil {
		return "", err
	}
	if size > zone.MaxUploadMb<<20 {
		return "", fmt.Errorf("the files are %s, and this Harbour takes up to %d MB. Add what the build does not need to .gitignore", megabytes(size), zone.MaxUploadMb)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	fmt.Fprintf(a.err, "Uploading %d files, %s\n", len(files)-len(skipped), megabytes(size))
	res, err := api.request(a.ctx, http.MethodPost, projectPath(p.ID)+"/upload", io.NopCloser(tmp), size, http.Header{"Content-Type": {"application/zip"}})
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct{ ID string }
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || out.ID == "" {
		return "", errors.New("the upload got an answer that makes no sense")
	}
	return out.ID, nil
}

func megabytes(n int64) string {
	if n < 100<<10 {
		return fmt.Sprintf("%d KB", max(1, n>>10))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// follow shows a deployment until it ends.
func (a *app) follow(api *client, p project, id string) error {
	var last struct {
		Deployment struct {
			Status string
			Error  *string
		}
	}
	err := api.stream(a.ctx, "/"+path.Join("deployments", url.PathEscape(id), "events"), func(event string, data []byte) error {
		switch event {
		case "log":
			var l struct{ Line string }
			if err := json.Unmarshal(data, &l); err != nil {
				return err
			}
			fmt.Fprintln(a.out, l.Line)
		case "state":
			return json.Unmarshal(data, &last)
		case "done":
			return errDone
		}
		return nil
	})
	if errors.Is(err, context.Canceled) {
		fmt.Fprintf(a.err, "\nStopped watching. The deployment carries on: %s/projects/%s/deployments/%s\n", api.url, p.ID, id)
	}
	if err != nil {
		return err
	}
	switch last.Deployment.Status {
	case "succeeded":
		fmt.Fprintf(a.err, "\nLive at %s\n", p.URL)
		return nil
	case "superseded":
		fmt.Fprintln(a.err, "\nA newer deployment replaced this one before it started.")
		return nil
	}
	reason := ""
	if last.Deployment.Error != nil {
		reason = ": " + *last.Deployment.Error
	}
	fmt.Fprintf(a.err, "\nThe deployment ended as %s%s\n", strings.ReplaceAll(last.Deployment.Status, "_", " "), reason)
	return errFailed
}

// logs follows the output of the running project.
func (a *app) logs() error {
	api, _, p, err := a.current()
	if err != nil {
		return err
	}
	if p.Last == nil {
		return fmt.Errorf("%s has not been deployed yet", p.Name)
	}
	var seen time.Time // after a reconnect the server repeats the last lines
	var before time.Time
	return api.stream(a.ctx, projectPath(p.ID)+"/logs?tail=200", func(event string, data []byte) error {
		switch event {
		case "start":
			before = seen
		case "lines":
			var v struct {
				Lines []struct {
					At   time.Time
					Line string
				}
				Skipped int
			}
			if err := json.Unmarshal(data, &v); err != nil {
				return err
			}
			if v.Skipped > 0 {
				fmt.Fprintf(a.err, "(%d lines left out)\n", v.Skipped)
			}
			for _, l := range v.Lines {
				if !l.At.After(before) {
					continue
				}
				fmt.Fprintln(a.out, l.Line)
				if l.At.After(seen) {
					seen = l.At
				}
			}
		}
		return nil
	})
}
