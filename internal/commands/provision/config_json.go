package provision

import (
	"io"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/schema"
)

type configResult struct {
	Schema               int                  `json:"schema"`
	SchemaVersion        string               `json:"schemaVersion"`
	Command              string               `json:"command"`
	Repo                 string               `json:"repo"`
	MainRoot             string               `json:"mainRoot"`
	Configured           bool                 `json:"configured"`
	Trunk                *string              `json:"trunk"`
	TrunkSource          *string              `json:"trunkSource"`
	BranchPrefix         *string              `json:"branchPrefix"`
	TypeSuffix           *string              `json:"typeSuffix"`
	BranchSuffix         *string              `json:"branchSuffix"`
	DefaultType          *string              `json:"defaultType"`
	Types                jsonout.List[string] `json:"types"`
	TypeNames            map[string]string    `json:"typeNames"`
	DeveloperConfigDirs  jsonout.List[string] `json:"developerConfigDirs"`
	DeveloperConfigFiles jsonout.List[string] `json:"developerConfigFiles"`
	CacheDirs            jsonout.List[string] `json:"cacheDirs"`
	RequiredBins         jsonout.List[string] `json:"requiredBins"`
	BuildInitEnabled     bool                 `json:"buildInitEnabled"`
	BuildInitCommand     *string              `json:"buildInitCommand"`
	ProvisionScript      bool                 `json:"provisionScript"`
}

// ConfigJSON prints the repository values resolved by Config as one JSON object.
func ConfigJSON(ctx *kit.Context, w io.Writer) error {
	c := ctx.Config
	suffix, _ := ctx.BranchSuffix()
	names, _ := ctx.TypeNames()
	if names == nil {
		names = map[string]string{}
	}
	return jsonout.WriteJSON(w, configResult{
		Schema: schema.MajorOf("config"), SchemaVersion: schema.VersionOf("config"), Command: "config",
		Repo: ctx.Repo.Name, MainRoot: ctx.Repo.MainRoot, Configured: ctx.Configured(),
		Trunk: jsonout.Strp(c.MainBranch), TrunkSource: ctx.TrunkSource(),
		BranchPrefix: jsonout.Strp(c.BranchPrefix), TypeSuffix: jsonout.Strp(c.TypeSuffix),
		BranchSuffix: jsonout.Strp(suffix), DefaultType: jsonout.Strp(c.DefaultType),
		Types: c.Types, TypeNames: names,
		DeveloperConfigDirs: c.DeveloperConfigDirs, DeveloperConfigFiles: c.DeveloperConfigFiles,
		CacheDirs: c.CacheDirs, RequiredBins: c.RequiredBins,
		BuildInitEnabled: c.BuildInitEnabled, BuildInitCommand: jsonout.Strp(c.BuildInitCommand),
		ProvisionScript: ctx.HasProvisionScript(),
	})
}
