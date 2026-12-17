package cmd

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"rmbl/internal/cli/apiclient"
	"rmbl/internal/pack"

	"github.com/spf13/cobra"
)

func init() {
	packCmd.AddCommand(newEditCmd("pack"))
	jobCmd.AddCommand(newEditCmd("job"))
}

// editFlags holds the values of "edit"; only flags the user set are sent.
type editFlags struct {
	description, license, tags, repo, path, registry string
}

func newEditCmd(kind string) *cobra.Command {
	var f editFlags
	cmd := &cobra.Command{
		Use:   "edit NAMESPACE/NAME",
		Short: fmt.Sprintf("Change a %s's description, licence, tags, repository or path", kind),
		Long: fmt.Sprintf(`Change the description, licence, tags, repository URL or file path of a %[1]s.

Only the flags you pass are changed. --tags replaces all tags: give a
comma-separated list, or "" to remove them. Tags are 2-20 characters of
a-z, 0-9 and -, at most 10. --description "" clears the description,
--path "" clears the file path and --license "" sets the licence to Unknown.
The name, type and namespace cannot be changed.

Needs a token with write scope: run "ramble login" or set RAMBLE_TOKEN (default registry only).

Examples:
  ramble %[1]s edit alice/mysql --tags database,sql
  ramble %[1]s edit alice/mysql --description "MySQL 8 on Nomad" --license MPL-2.0
  ramble %[1]s edit alice/mysql --tags ""`, kind),
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runEdit(cmd, kind, args[0], f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.description, "description", "", "New description")
	fl.StringVar(&f.license, "license", "", "New licence, e.g. MPL-2.0")
	fl.StringVar(&f.tags, "tags", "", "Comma-separated tags; replaces all tags")
	fl.StringVar(&f.repo, "repo", "", "New Git repository URL")
	fl.StringVar(&f.path, "path", "", "New path of the "+kind+" inside the repository")
	fl.StringVarP(&f.registry, "registry", "r", "", "Registry name (default: the default registry)")
	return cmd
}

// splitTags turns "a, B,,c" into ["a","b","c"]: trimmed, lowercased, empty
// pieces dropped. The registry checks the rest and names any bad tag.
func splitTags(raw string) []string {
	out := []string{}
	for t := range strings.SplitSeq(raw, ",") {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// editBody builds the PATCH body from the flags the user set.
func editBody(cmd *cobra.Command, f editFlags) (apiclient.UpdateResourceJSONRequestBody, error) {
	var body apiclient.UpdateResourceJSONRequestBody
	changed := cmd.Flags().Changed
	if changed("description") {
		body.Description = &f.description
	}
	if changed("license") {
		body.License = &f.license
	}
	if changed("tags") {
		tags := splitTags(f.tags)
		body.Tags = &tags
	}
	if changed("repo") {
		repo := strings.TrimSpace(f.repo)
		if repo == "" {
			return body, errors.New("--repo must not be empty")
		}
		body.RepositoryUrl = &repo
	}
	if changed("path") {
		p, err := cleanRepoPath(f.path)
		if err != nil {
			return body, err
		}
		body.FilePath = &p
	}
	if body == (apiclient.UpdateResourceJSONRequestBody{}) {
		return body, errors.New("nothing to change: pass at least one of --description, --license, --tags, --repo or --path")
	}
	return body, nil
}

func runEdit(cmd *cobra.Command, kind, arg string, f editFlags) error {
	ns, name, err := parseRef(arg)
	if err != nil {
		return err
	}
	body, err := editBody(cmd, f)
	if err != nil {
		return err
	}
	client, _, err := apiClientFor(f.registry)
	if err != nil {
		return err
	}
	ctx := cmd.Context()

	existing, err := lookupResource(ctx, client, kind, "edit", ns, name)
	if err != nil {
		return err
	}

	resp, err := client.UpdateResourceWithResponse(ctx, existing.Id, body)
	if err != nil {
		return err
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return apiError(resp.StatusCode(), resp.Body)
	}
	r := resp.JSON200
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Updated %s %s/%s\n\n", kind, pack.Printable(r.Namespace), pack.Printable(r.Name))
	printResourceFields(out, &pack.PackDetail{
		ID:            r.Id,
		Name:          r.Name,
		Namespace:     r.Namespace,
		Description:   r.Description,
		RepositoryURL: r.RepositoryUrl,
		FilePath:      r.FilePath,
		License:       r.License,
		Tags:          r.Tags,
	})
	return nil
}
