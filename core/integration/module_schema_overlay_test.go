package core

// These tests cover the schema-overlay entries of a workspace module in
// dagger.toml: new default values for the optional arguments of its
// constructor and functions, which a call that passes the argument overrides.

import (
	"context"
	"crypto/rand"
	"strings"

	"dagger.io/dagger"
	"dagger.io/dagger/core"
	"github.com/dagger/testctx"
	"github.com/stretchr/testify/require"
)

const schemaOverlayPrefsManifest = `name = "prefs"
engineVersion = "latest"
source = "."

[runtime]
source = "dang"
`

const schemaOverlayPrefsSource = `enum Level {
  LOW
  HIGH
}

type Prefs {
  let jobs: Int! = 0
  let seenToken: String! = ""

  new(jobs: Int! = 1, token: Secret) {
    self.jobs = jobs
    let t = token
    self.seenToken = if (t == null) { "null" } else { if (t.plaintext == "s3cr3t") { "ok" } else { "wrong" } }
    self
  }

  pub seen: String! { seenToken }

  pub value: Int! { jobs }

  pub build(platform: String! = "linux/amd64", level: Level! = Level.LOW, race: Boolean! = false, shards: [Int!]! = [1]): String! {
    platform + " " + JSON.encode(level) + " " + JSON.encode(race) + " " + JSON.encode(shards)
  }

  pub tokenState(token: Secret): String! {
    let t = token
    if (t == null) { "null" } else { if (t.plaintext == "s3cr3t") { "ok" } else { "wrong" } }
  }

  pub data(dir: Directory): String! {
    let d = dir
    if (d == null) { "null" } else { d.file("x").contents }
  }

  pub viaSelf: String! { prefs.tokenState }

  pub greet(name: String!): String! { "hi " + name }

  pub gen(token: Secret): Changeset! @generate {
    let t = token
    directory.withNewFile("generated", if (t == null) { "null" } else { t.plaintext }).changes(directory)
  }

  pub extra: Extra! { Extra() }
}

type Extra {
  pub shout(word: String! = "hey"): String! { word }
}
`

func schemaOverlayEntry(object, function, argument, value string) string {
	entry := "\n[[modules.prefs.schema-overlay]]\nobject = \"" + object + "\"\n"
	if function != "" {
		entry += "function = \"" + function + "\"\n"
	}
	return entry + "argument = \"" + argument + "\"\ndefault-value = " + value + "\n"
}

const schemaOverlayPrefsModule = `[modules.prefs]
source = "prefs"
`

// schemaOverlayNumbers holds no string, so it cannot name an object.
var schemaOverlayNumbers = schemaOverlayEntry("Prefs", "", "jobs", "8") +
	schemaOverlayEntry("Prefs", "build", "race", "true") +
	schemaOverlayEntry("Prefs", "build", "shards", "[2, 3]")

var schemaOverlayScalars = schemaOverlayNumbers + schemaOverlayEntry("Prefs", "build", "level", `"HIGH"`)

var schemaOverlayConfig = schemaOverlayPrefsModule + "main = true\n" +
	schemaOverlayScalars +
	schemaOverlayEntry("Prefs", "build", "platform", `"linux/arm64"`) +
	schemaOverlayEntry("Prefs", "", "token", `"env://PREFS_TOKEN"`) +
	schemaOverlayEntry("Prefs", "tokenState", "token", `"env://PREFS_TOKEN"`) +
	schemaOverlayEntry("Prefs", "gen", "token", `"env://PREFS_TOKEN"`) +
	schemaOverlayEntry("Prefs", "data", "dir", `"./data"`) +
	schemaOverlayEntry("Extra", "shout", "word", `"overlaid"`) + `
[[env.ci.modules.prefs.schema-overlay]]
object = "Prefs"
function = "build"
argument = "platform"
default-value = "linux/riscv64"
`

func schemaOverlayBase(t *testctx.T, c *dagger.Client, config string) *core.Container {
	return goGitBase(t, c).
		WithNewFile("dagger.toml", config).
		WithNewFile("prefs/dagger-module.toml", schemaOverlayPrefsManifest).
		WithNewFile("prefs/main.dang", schemaOverlayPrefsSource).
		WithNewFile("data/x", "overlay-data").
		WithNewFile("other/x", "other-data").
		WithEnvVariable("PREFS_TOKEN", "s3cr3t").
		WithEnvVariable("OTHER_TOKEN", "nope")
}

func (WorkspaceSuite) TestSchemaOverlay(ctx context.Context, t *testctx.T) {
	c := connect(ctx, t)
	base := schemaOverlayBase(t, c, schemaOverlayConfig)
	dagger := func(ctr *core.Container, args ...string) (string, error) {
		return ctr.WithExec(append([]string{"dagger"}, args...)).Stdout(ctx)
	}

	t.Run("a call that omits the argument gets the overlay", func(ctx context.Context, t *testctx.T) {
		for args, want := range map[string]string{
			"value":       "8",
			"seen":        "ok",
			"build":       `linux/arm64 "HIGH" true [2,3]`,
			"token-state": "ok",
			"data":        "overlay-data",
			"extra shout": "overlaid",
			"via-self":    "ok",
		} {
			out, err := dagger(base, append([]string{"call"}, strings.Fields(args)...)...)
			require.NoError(t, err, args)
			require.Equal(t, want, out, args)
		}
	})

	t.Run("an argument the call passes wins", func(ctx context.Context, t *testctx.T) {
		for args, want := range map[string]string{
			"--jobs=3 value":                 "3",
			"--token=env://OTHER_TOKEN seen": "wrong",
			"build --platform=linux/s390x --level=LOW --race=false --shards=5": `linux/s390x "LOW" false [5]`,
			"token-state --token=env://OTHER_TOKEN":                            "wrong",
			"data --dir=./other":                                               "other-data",
			"extra shout --word=own":                                           "own",
		} {
			out, err := dagger(base, append([]string{"call"}, strings.Fields(args)...)...)
			require.NoError(t, err, args)
			require.Equal(t, want, out, args)
		}
	})

	t.Run("help shows a scalar overlay, never an object's", func(ctx context.Context, t *testctx.T) {
		out, err := dagger(base, "call", "build", "--help")
		require.NoError(t, err)
		require.Regexp(t, `--platform string +\(default "linux/arm64"\)`, trimDaggerFunctionUsageText(out))
		require.Regexp(t, `--race +\(default true\)`, trimDaggerFunctionUsageText(out))
		out, err = dagger(base, "call", "token-state", "--help")
		require.NoError(t, err)
		require.Contains(t, out, "--token Secret")
		require.NotContains(t, out, "PREFS_TOKEN")
	})

	t.Run("raw query", func(ctx context.Context, t *testctx.T) {
		out, err := base.With(daggerQuery(`{ value build tokenState data }`)).Stdout(ctx)
		require.NoError(t, err)
		require.JSONEq(t, `{"value":8,"build":"linux/arm64 \"HIGH\" true [2,3]","tokenState":"ok","data":"overlay-data"}`, out)
	})

	t.Run("env overlay", func(ctx context.Context, t *testctx.T) {
		out, err := dagger(base, "--env=ci", "call", "build")
		require.NoError(t, err)
		require.Equal(t, `linux/riscv64 "HIGH" true [2,3]`, out)
	})

	// Each object is resolved again when a call omits its argument, so a
	// changed secret or directory reaches the call, through a self call too.
	t.Run("a changed object is not replayed", func(ctx context.Context, t *testctx.T) {
		changed := base.WithEnvVariable("PREFS_TOKEN", "changed").WithNewFile("data/x", "changed-data")
		for args, want := range map[string]string{"seen": "wrong", "token-state": "wrong", "via-self": "wrong", "data": "changed-data"} {
			out, err := dagger(changed, "call", args)
			require.NoError(t, err, args)
			require.Equal(t, want, out, args)
		}
	})

	// A generator's projection passes its inputs back to the function as
	// arguments: the object the overlay resolved must not be one of them, so
	// that the function's own call resolves it.
	t.Run("a generator's call does not hold the resolved object", func(ctx context.Context, t *testctx.T) {
		ctr := base.WithEnvVariable("NO_COLOR", "1").WithExec([]string{"dagger", "--progress=plain", "generate", "-y"})
		out, err := ctr.CombinedOutput(ctx)
		require.NoError(t, err)
		require.Contains(t, out, "Prefs.gen")
		require.NotContains(t, out, "token: Address.secret")
		generated, err := ctr.File("generated").Contents(ctx)
		require.NoError(t, err)
		require.Equal(t, "s3cr3t", generated)
	})

	t.Run("a setting of the same constructor argument wins", func(ctx context.Context, t *testctx.T) {
		out, err := dagger(base.WithNewFile("dagger.toml", schemaOverlayPrefsModule+"main = true\nsettings.jobs = 5\n"+schemaOverlayNumbers), "call", "value")
		require.NoError(t, err)
		require.Equal(t, "5", out)
	})

	t.Run("a dependency gets the code's default", func(ctx context.Context, t *testctx.T) {
		ctr := base.
			WithNewFile("user/dagger-module.toml", "name = \"user\"\nengineVersion = \"latest\"\nsource = \".\"\n\n[runtime]\nsource = \"dang\"\n\n[[dependencies]]\nname = \"prefs\"\nsource = \"../prefs\"\n").
			WithNewFile("user/main.dang", "type User {\n  pub value: Int! { prefs.value }\n}\n")
		out, err := ctr.With(daggerCallAt("user", "value")).Stdout(ctx)
		require.NoError(t, err)
		require.Equal(t, "1", out)
	})

	t.Run("a Secret may be a module's function", func(ctx context.Context, t *testctx.T) {
		out, err := dagger(base.
			WithNewFile("vault/dagger-module.toml", "name = \"vault\"\nengineVersion = \"latest\"\nsource = \".\"\n\n[runtime]\nsource = \"dang\"\n").
			WithNewFile("vault/main.dang", "type Vault {\n  pub token: Secret! { setSecret(\"vault-token\", \"s3cr3t\") }\n}\n").
			WithNewFile("dagger.toml", schemaOverlayPrefsModule+"main = true\n\n[modules.vault]\nsource = \"vault\"\n"+
				schemaOverlayEntry("Prefs", "tokenState", "token", `"dag://vault/token"`)),
			"call", "token-state")
		require.NoError(t, err)
		require.Equal(t, "ok", out)
	})

	// The failed asModule span still shows the overlay, as it shows settings:
	// --silent keeps the output to the error.
	t.Run("the error does not echo an invalid Secret", func(ctx context.Context, t *testctx.T) {
		_, err := base.
			WithNewFile("dagger.toml", schemaOverlayPrefsModule+"main = true\n"+schemaOverlayEntry("Prefs", "tokenState", "token", `"hunter2"`)).
			WithExec([]string{"dagger", "--silent", "call", "value"}).
			Stdout(ctx)
		requireErrOut(t, err, "never plain text")
		var execErr *core.ExecError
		require.ErrorAs(t, err, &execErr)
		require.NotContains(t, err.Error()+execErr.Stdout+execErr.Stderr, "hunter2")
	})

	for _, tc := range []struct {
		name, entry, want string
	}{
		{"required argument", schemaOverlayEntry("Prefs", "greet", "name", `"x"`), `argument "name" is required`},
		{"unknown function", schemaOverlayEntry("Prefs", "nope", "x", `"x"`), `function "nope" not found`},
		{"unknown argument", schemaOverlayEntry("Prefs", "build", "nope", `"x"`), `argument "nope" not found`},
		{"constructor of another object", schemaOverlayEntry("Extra", "", "word", `"x"`), `is not the main object`},
		{"value of another type", schemaOverlayEntry("Prefs", "", "jobs", `"8"`), `does not fit type Int`},
		{"secret without a provider", schemaOverlayEntry("Prefs", "tokenState", "token", `"postgres://user:pass@host"`), `never plain text`},
		{"two entries for one argument", schemaOverlayEntry("Prefs", "", "jobs", "8") + schemaOverlayEntry("Prefs", "", "jobs", "9"), `another entry targets the same argument`},
	} {
		t.Run("invalid entry: "+tc.name, func(ctx context.Context, t *testctx.T) {
			_, err := base.
				WithNewFile("dagger.toml", schemaOverlayPrefsModule+"main = true\n"+tc.entry).
				WithExec([]string{"dagger", "call", "value"}).
				Stdout(ctx)
			requireErrOut(t, err, "modules.prefs.schema-overlay[")
			requireErrOut(t, err, tc.want)
		})
	}
}

const schemaOverlayCallerSource = `package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Caller struct{}

func (m *Caller) Lookup(
	ctx context.Context,
	path string,
	// +optional
	jobs int,
	// +optional
	ownToken bool,
) (string, error) {
	if err := dag.ServeModule(ctx, "/prefs"); err != nil {
		return "", err
	}
	q := dag.QueryBuilder().Select("prefs")
	if jobs != 0 {
		q = q.Arg("jobs", jobs)
	}
	q = q.Select(path)
	if ownToken {
		q = q.Arg("token", dag.SetSecret("mine", "caller-value"))
	}
	var out any
	if err := q.Bind(&out).Execute(ctx); err != nil {
		return "", err
	}
	return fmt.Sprint(out), nil
}

// Stamped adds the time the call ran, which a cache hit repeats.
func (m *Caller) Stamped(ctx context.Context, path string) (string, error) {
	out, err := m.Lookup(ctx, path, 0, false)
	return out + " at " + strconv.FormatInt(time.Now().UnixNano(), 10), err
}

// Probe compares the recipe of the Prefs that the schema overlay gave a
// secret with one the caller gave its own secret, and of two Prefs the caller
// gave each its own secret. It returns the plaintext of every secret that it
// can load from the handles the comparison returns.
func (m *Caller) Probe(ctx context.Context) (string, error) {
	if err := dag.ServeModule(ctx, "/prefs"); err != nil {
		return "", err
	}
	var ids []string
	for _, token := range []string{"", "mine-a", "mine-b"} {
		q := dag.QueryBuilder().Select("prefs")
		if token != "" {
			q = q.Arg("token", dag.SetSecret("own-"+token, token))
		}
		var id string
		if err := q.Select("id").Bind(&id).Execute(ctx); err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	var raw string
	if err := dag.QueryBuilder().Select("__recipeDifferences").
		Arg("a", []string{ids[0], ids[1]}).Arg("b", []string{ids[1], ids[2]}).
		Bind(&raw).Execute(ctx); err != nil {
		return "", err
	}
	var pairs []struct{ Differences []struct{ A, B string } }
	if err := json.Unmarshal([]byte(raw), &pairs); err != nil {
		return "", err
	}
	var loaded []string
	for _, pair := range pairs {
		for _, diff := range pair.Differences {
			for _, handle := range []string{diff.A, diff.B} {
				var plaintext string
				if handle != "" && dag.QueryBuilder().Select("node").Arg("id", handle).InlineFragment("Secret").Select("plaintext").Bind(&plaintext).Execute(ctx) == nil {
					loaded = append(loaded, plaintext)
				}
			}
		}
	}
	return strings.Join(loaded, ","), nil
}
`

// A module that the workspace declares as a client of prefs gets the
// overlay when it serves prefs.
func (ModuleLoadingSuite) TestServeModuleSchemaOverlay(ctx context.Context, t *testctx.T) {
	config := func(overlay string) string {
		return schemaOverlayPrefsModule + overlay + `
[modules.caller]
source = "caller"

[modules.go]
source = "go"

[sdks.go]
module = "go"

[sdks.go.scopes.caller]
is-module = true
clients = ["./prefs"]
`
	}
	objects := schemaOverlayEntry("Prefs", "", "token", `"env://PREFS_TOKEN"`) +
		schemaOverlayEntry("Prefs", "tokenState", "token", `"env://PREFS_TOKEN"`)
	workdir := func(t *testctx.T, overlay string) *core.Container {
		return schemaOverlayBase(t, connect(ctx, t), config(overlay)).
			WithNewFile("caller/dagger.json", serveTreeCallerManifest).
			WithNewFile("caller/main.go", schemaOverlayCallerSource).
			// A caller source of its own keeps earlier runs' cache entries out.
			WithNewFile("caller/subtest.go", "package main\n\n// "+t.Name()+"\n")
	}
	call := func(ctr *core.Container, args ...string) string {
		out, err := ctr.With(daggerCallAt("caller", args...)).Stdout(ctx)
		require.NoError(t, err)
		return out
	}
	// stamped runs in a session of its own, so only the cache connects one
	// run to the next.
	stamped := func(ctr *core.Container, path string) string {
		out, err := ctr.
			WithEnvVariable("CACHE_BUST", rand.Text()).
			WithExec([]string{"dagger", "call", "-m", "caller", "stamped", "--path", path}, core.ContainerWithExecOpts{
				DaggerInDaggerNewSession: true,
			}).
			Stdout(ctx)
		require.NoError(t, err)
		return out
	}

	t.Run("the client gets the overlay, and its own arguments win", func(ctx context.Context, t *testctx.T) {
		ctr := workdir(t, schemaOverlayScalars+objects)
		require.Equal(t, "8", call(ctr, "lookup", "--path", "value"))
		require.Equal(t, "3", call(ctr, "lookup", "--path", "value", "--jobs", "3"))
		require.Equal(t, "ok", call(ctr, "lookup", "--path", "tokenState"))
		require.Equal(t, "wrong", call(ctr, "lookup", "--path", "tokenState", "--own-token"))
	})

	t.Run("a caller whose scope lists no client gets the code's default", func(ctx context.Context, t *testctx.T) {
		ctr := workdir(t, schemaOverlayScalars)
		ctr = ctr.WithNewFile("dagger.toml", strings.Replace(config(schemaOverlayScalars), "clients = [\"./prefs\"]\n", "", 1))
		require.Equal(t, "1", call(ctr, "lookup", "--path", "value"))
	})

	t.Run("a caller cannot load the secret the overlay resolved", func(ctx context.Context, t *testctx.T) {
		loaded := call(workdir(t, objects), "probe")
		require.Contains(t, loaded, "mine-a", "the probe must load a secret that is in a recipe")
		require.NotContains(t, loaded, "s3cr3t")
	})

	// Overlays that cannot name an object key the caller on the config alone,
	// so a new session reuses its result; an edit of the config does not.
	t.Run("a number overlay caches across sessions until dagger.toml changes", func(ctx context.Context, t *testctx.T) {
		ctr := workdir(t, schemaOverlayNumbers)
		first := stamped(ctr, "value")
		require.Regexp(t, `^8 at \d+$`, first)
		require.Equal(t, first, stamped(ctr, "value"))
		edited := ctr.WithNewFile("dagger.toml", config(strings.Replace(schemaOverlayNumbers, "default-value = 8", "default-value = 9", 1)))
		require.Regexp(t, `^9 at \d+$`, stamped(edited, "value"))
	})

	t.Run("a changed secret re-runs the caller", func(ctx context.Context, t *testctx.T) {
		ctr := workdir(t, objects)
		require.Regexp(t, `^ok at \d+$`, stamped(ctr, "tokenState"))
		require.Regexp(t, `^wrong at \d+$`, stamped(ctr.WithEnvVariable("PREFS_TOKEN", "changed"), "tokenState"))
	})

	// A program's generated Go client omits a zero value, as it omits an
	// argument it is not given.
	t.Run("a generated Go client of a program gets the overlay", func(ctx context.Context, t *testctx.T) {
		ctr := schemaOverlayBase(t, connect(ctx, t), schemaOverlayPrefsModule+schemaOverlayNumbers+objects+`
[modules.go]
source = "dagger.io/sdk/go"

[sdks.go]
module = "go"

[sdks.go.scopes.app]
clients = ["./prefs"]
`).
			WithNewFile("app/go.mod", "module app\n\ngo 1.23\n").
			WithNewFile("app/main.go", "package main\n\nfunc main() {}\n").
			WithExec([]string{"dagger", "generate", "-y"}).
			WithNewFile("app/main.go", schemaOverlayProgramSource).
			WithWorkdir("/work/app")
		for jobs, want := range map[string]string{"0": "8 ok", "3": "3 ok"} {
			out, err := ctr.WithExec([]string{"dagger", "api", "with-session", "go", "run", ".", jobs}).Stdout(ctx)
			require.NoError(t, err, jobs)
			require.Equal(t, want, out, jobs)
		}
	})
}

const schemaOverlayProgramSource = `package main

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"app/internal/dagger/clients/prefs"
)

func main() {
	ctx := context.Background()
	jobs, err := strconv.Atoi(os.Args[1])
	if err != nil {
		panic(err)
	}
	client := prefs.New(prefs.PrefsOpts{Jobs: jobs})
	value, err := client.Value(ctx)
	if err != nil {
		panic(err)
	}
	state, err := client.TokenState(ctx)
	if err != nil {
		panic(err)
	}
	fmt.Print(value, " ", state)
}
`
