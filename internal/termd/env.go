package termd

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Every variable Iwato sets comes with a shadow, __IWATO_NAME, of the same
// value: a variable that differs from its shadow is the owner's own, and is
// left alone. envIndex lists the names, so that a shell started before a
// change (tmux, the desktop) drops what Iwato no longer sets.
const (
	envShadow = "__IWATO_"
	envIndex  = "__iwato_vars"
)

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// maxEnv bounds the variables together: Linux starts no process with one
// entry of 128 KiB.
const maxEnv = 120 << 10

func (e Env) check() error {
	size := 0
	for name, value := range e.Vars {
		if size += len(name) + len(value); size > maxEnv {
			return errors.New("the variables are too large")
		}
		if !envName.MatchString(name) || strings.HasPrefix(strings.ToUpper(name), "__IWATO_") {
			return fmt.Errorf("invalid variable name %q", name)
		}
		if strings.Contains(value, "\x00") {
			return fmt.Errorf("the value of %s has a NUL", name)
		}
	}
	return nil
}

func (e Env) names() []string { return slices.Sorted(maps.Keys(e.Vars)) }

// environ is base with the variables it does not have: those it has are the
// owner's own (the image's).
func (e Env) environ(base []string) []string {
	env := slices.Clone(base)
	for _, n := range e.names() {
		if slices.ContainsFunc(base, func(kv string) bool { return strings.HasPrefix(kv, n+"=") }) {
			continue
		}
		env = append(env, n+"="+e.Vars[n], envShadow+n+"="+e.Vars[n])
	}
	return append(env, envIndex+"="+strings.Join(e.names(), " "))
}

// EnvScript is the file shells source (POSIX, without relying on word splitting, which zsh lacks).
func EnvScript(e Env) string {
	// Whether $1 is as Iwato left it: both unset, or both set to the same.
	const own = `[ "${%[1]s+x}${%[1]s-}" = "${__IWATO_%[1]s+x}${__IWATO_%[1]s-}" ]`
	names := strings.Join(e.names(), " ")
	var b strings.Builder
	b.WriteString(`# Written by Iwato; edits here are lost.
# Set your own values in ~/.bashrc.
__iwato_rest="${__iwato_vars-} "
while [ -n "$__iwato_rest" ]; do
  __iwato_v=${__iwato_rest%% *}
  __iwato_rest=${__iwato_rest#* }
  case $__iwato_v in '' | [0-9]* | *[!A-Za-z0-9_]*) continue ;; esac
  case " ` + names + ` " in *" $__iwato_v "*) continue ;; esac
  eval "if ` + strings.NewReplacer(`"`, `\"`, `$`, `\$`, `%[1]s`, `$__iwato_v`).Replace(own) + `; then unset $__iwato_v; fi; unset __IWATO_$__iwato_v"
done
unset __iwato_rest __iwato_v
`)
	for _, n := range e.names() {
		v := "'" + strings.ReplaceAll(e.Vars[n], "'", `'\''`) + "'"
		fmt.Fprintf(&b, "if "+own+"; then export %[1]s=%[2]s __IWATO_%[1]s=%[2]s; fi\n", n, v)
	}
	fmt.Fprintf(&b, "export %s='%s'\n", envIndex, names)
	return b.String()
}
