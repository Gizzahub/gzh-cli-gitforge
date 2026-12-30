# CLAUDE.md - gz-git CLI Module Guide

Module-specific guidelines for the gz-git CLI module.

**Parent**: See `cmd/AGENTS_COMMON.md` for common rules.

______________________________________________________________________

## Module Overview

**Purpose**: Git operations CLI for repository management
**Binary**: `gz-git`
**Entry Point**: `main.go`

______________________________________________________________________

## Command Structure

### Root Command (`root.go`)

- Defines the root Cobra command
- Registers all subcommands in `init()`
- Handles global flags (--verbose, --debug)

### Adding New Commands

1. Create `{command}.go` file:

```go
var myCmd = &cobra.Command{
    Use:   "mycommand",
    Short: "Brief description",
    Long:  `Detailed description...`,
    RunE: func(cmd *cobra.Command, args []string) error {
        // Use pkg/ for business logic
        return pkg.DoSomething(args)
    },
}

func init() {
    rootCmd.AddCommand(myCmd)
    myCmd.Flags().StringP("flag", "f", "", "Flag description")
}
```

2. Register in `init()` of the command file

______________________________________________________________________

## Key Patterns

### Flag Handling

```go
func init() {
    myCmd.Flags().StringP("branch", "b", "", "Branch name")
    myCmd.Flags().BoolP("force", "f", false, "Force operation")
    myCmd.Flags().StringSliceP("include", "i", nil, "Patterns to include")
}
```

### Using Internal Packages

```go
import (
    "github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

func runClone(url, path string) error {
    // Use gitcmd for safe execution
    output, err := gitcmd.Run("clone", url, path)
    if err != nil {
        return fmt.Errorf("clone failed: %w", err)
    }

    // Use parser for output processing
    result := parser.ParseCloneOutput(output)
    return nil
}
```

### Using Public Packages

```go
import (
    "github.com/gizzahub/gzh-cli-gitforge/pkg/repository"
    "github.com/gizzahub/gzh-cli-gitforge/pkg/branch"
    "github.com/gizzahub/gzh-cli-gitforge/pkg/provider"
    "github.com/gizzahub/gzh-cli-gitforge/pkg/reposync"
    "github.com/gizzahub/gzh-cli-gitforge/pkg/scanner"
)

func runBranch(name string) error {
    repo, err := repository.Open(".")
    if err != nil {
        return err
    }

    return branch.Create(repo, name)
}
```

### Error Handling

- Use `RunE` instead of `Run`
- Return errors, don't `os.Exit()` directly
- Wrap errors with context

```go
RunE: func(cmd *cobra.Command, args []string) error {
    if len(args) < 1 {
        return fmt.Errorf("repository URL required")
    }

    if err := doOperation(args[0]); err != nil {
        return fmt.Errorf("operation failed: %w", err)
    }

    return nil
},
```

### Output

- Use `fmt.Println` for normal output
- Use `fmt.Fprintln(os.Stderr, ...)` for errors
- Declare a core output policy on every command. Use `cliutil.BindOutput` for single documents and `cli.DeclareTextOutput` for human-only commands. Check the registered tree with `cli.ValidateOutputTree`.

______________________________________________________________________

## Testing

```go
func TestCloneCommand(t *testing.T) {
    // Create temporary directory
    dir := t.TempDir()

    // Test command execution
    cmd := rootCmd
    cmd.SetArgs([]string{"clone", "https://github.com/test/repo", dir})

    err := cmd.Execute()
    if err != nil {
        t.Errorf("unexpected error: %v", err)
    }
}
```

______________________________________________________________________

## Dependencies

- `github.com/spf13/cobra` - CLI framework
- `internal/gitcmd` - Safe git execution
- `pkg/*` - Business logic packages (git output parsing lives with its consumer,
  e.g. `pkg/repository/porcelain.go`)

______________________________________________________________________

**Last Updated**: 2026-01-23
