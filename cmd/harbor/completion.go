package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/arthurdaquinosilva/harbor/internal/config"
	"github.com/arthurdaquinosilva/tuikit/style"
)

// runCompletion prints a shell's completion script and returns the exit
// status.
func runCompletion(shell string, stdout, stderr io.Writer) int {
	script, ok := map[string]string{"bash": bashCompletion, "zsh": zshCompletion, "fish": fishCompletion}[shell]
	if !ok {
		fmt.Fprintln(stderr, "usage: harbor completion bash|zsh|fish")
		return 2
	}
	io.WriteString(stdout, strings.NewReplacer("@TABS@", strings.Join(config.Tabs, " "), "@THEMES@", strings.Join(style.Names(), " "), "@CARDS@", strings.Join(style.CardStyles(), " ")).Replace(script))
	return 0
}

// Install: eval "$(harbor completion bash)" in ~/.bashrc (source <(…) does
// nothing in the bash 3.2 that macOS has).
const bashCompletion = `# bash completion for harbor
_harbor() {
    local cur prev cmd
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"
    cmd="${COMP_WORDS[1]}"
    case "$prev" in
        --tab) COMPREPLY=($(compgen -W "@TABS@" -- "$cur")); return ;;
        --theme) COMPREPLY=($(compgen -W "@THEMES@" -- "$cur")); return ;;
        --cards) COMPREPLY=($(compgen -W "@CARDS@" -- "$cur")); return ;;
        --record|--config|--debug) COMPREPLY=($(compgen -f -- "$cur")); return ;;
        --host|--interval|--duration|--speed|--rewind) return ;;
    esac
    case "$cmd" in
        record) COMPREPLY=($(compgen -W "--host --interval --duration --debug --config" -f -- "$cur")) ;;
        replay) COMPREPLY=($(compgen -W "--speed --theme --cards --rewind --no-mouse --config" -f -- "$cur")) ;;
        why) COMPREPLY=($(compgen -W "--host --demo --config $(docker ps -a --format '{{.Names}}' 2>/dev/null)" -- "$cur")) ;;
        doctor) COMPREPLY=($(compgen -W "--host --config" -- "$cur")) ;;
        config) COMPREPLY=($(compgen -W "--init --config" -- "$cur")) ;;
        completion) COMPREPLY=($(compgen -W "bash zsh fish" -- "$cur")) ;;
        *)
            if [[ $COMP_CWORD -eq 1 && "$cur" != -* ]]; then
                COMPREPLY=($(compgen -W "doctor why record replay config completion" -- "$cur"))
            else
                COMPREPLY=($(compgen -W "--host --demo --interval --tab --theme --cards --rewind --record --config --no-state --no-mouse --debug --version --help" -- "$cur"))
            fi ;;
    esac
}
complete -F _harbor harbor
`

// Install: harbor completion zsh > "${fpath[1]}/_harbor"
const zshCompletion = `#compdef harbor
# zsh completion for harbor

_harbor() {
    local -a commands ui_flags
    commands=(
        'doctor:find the engine and explain each step'
        'why:say what is wrong, without the UI'
        'record:record what the engine answers, without the UI'
        'replay:play a recording back in the UI'
        'config:show where settings live, or create a settings file'
        'completion:print a shell completion script'
    )
    ui_flags=(
        '--host[the engine: a socket, or ssh\://user@host]:address:'
        '--demo[show a made-up engine]'
        '--interval[time between readings]:duration (e.g. 1s):'
        '--tab[view at startup]:view:(@TABS@)'
        '--theme[colour theme]:theme:(@THEMES@)'
        '--cards[card style]:style:(@CARDS@)'
        '--rewind[how much of the past to keep]:duration (e.g. 30m, 0 = off):'
        '--record[also record to a file]:file:_files'
        '--config[settings file]:file:_files'
        '--no-state[neither restore nor save the session]'
        '--no-mouse[disable mouse support]'
        '--debug[log every API request]:file:_files'
        '--version[print the version]'
    )
    if (( CURRENT == 2 )) && [[ $words[2] != -* ]]; then
        _describe 'command' commands
        return
    fi
    case $words[2] in
        record) _arguments '--host[the engine]:address:' '--interval[time between readings]:duration:' '--duration[stop after]:duration:' '--debug[log every API request]:file:_files' '--config[settings file]:file:_files' '*:file:_files' ;;
        replay) _arguments '--speed[recorded seconds per second]:speed:' '--theme[colour theme]:theme:(@THEMES@)' '--cards[card style]:style:(@CARDS@)' '--rewind[how much of the past to keep]:duration:' '--no-mouse[disable mouse support]' '--config[settings file]:file:_files' '*:recording:_files' ;;
        why) _arguments '--host[the engine]:address:' '--demo[ask about a made-up engine]' '--config[settings file]:file:_files' '*:container:($(docker ps -a --format "{{.Names}}" 2>/dev/null))' ;;
        doctor) _arguments '--host[the engine]:address:' '--config[settings file]:file:_files' ;;
        config) _arguments '--init[create the settings file]' '--config[settings file]:file:_files' ;;
        completion) _values 'shell' bash zsh fish ;;
        *) _arguments $ui_flags ;;
    esac
}

if [ "$funcstack[1]" = "_harbor" ]; then
    _harbor "$@"
else
    compdef _harbor harbor
fi
`

// Install: harbor completion fish > ~/.config/fish/completions/harbor.fish
const fishCompletion = `# fish completion for harbor
set -l cmds doctor why record replay config completion
set -l ui "not __fish_seen_subcommand_from $cmds"
complete -c harbor -f
complete -c harbor -n "$ui" -a doctor -d 'find the engine and explain each step'
complete -c harbor -n "$ui" -a why -d 'say what is wrong, without the UI'
complete -c harbor -n "$ui" -a record -d 'record what the engine answers'
complete -c harbor -n "$ui" -a replay -d 'play a recording back'
complete -c harbor -n "$ui" -a config -d 'show or create settings'
complete -c harbor -n "$ui" -a completion -d 'print a completion script'
complete -c harbor -n "__fish_seen_subcommand_from why" -a "(command -q docker; and docker ps -a --format '{{.Names}}' 2>/dev/null)"
complete -c harbor -n "__fish_seen_subcommand_from why; or $ui" -l demo -d 'show a made-up engine'
complete -c harbor -n "$ui" -l tab -x -a '@TABS@' -d 'view at startup'
complete -c harbor -n "$ui" -l record -r -F -d 'also record to a file'
complete -c harbor -n "$ui" -l no-state -d 'do not remember the session'
complete -c harbor -n "$ui" -l version -d 'print the version'
complete -c harbor -n "__fish_seen_subcommand_from record doctor why; or $ui" -l host -x -d 'the engine: a socket, or ssh://user@host'
complete -c harbor -n "__fish_seen_subcommand_from record; or $ui" -l interval -x -d 'time between readings'
complete -c harbor -n "__fish_seen_subcommand_from record; or $ui" -l debug -r -F -d 'log every API request'
complete -c harbor -n "__fish_seen_subcommand_from replay; or $ui" -l theme -x -a '@THEMES@' -d 'colour theme'
complete -c harbor -n "__fish_seen_subcommand_from replay; or $ui" -l cards -x -a '@CARDS@' -d 'card style'
complete -c harbor -n "__fish_seen_subcommand_from replay; or $ui" -l rewind -x -d 'how much of the past to keep'
complete -c harbor -n "__fish_seen_subcommand_from replay; or $ui" -l no-mouse -d 'disable mouse support'
complete -c harbor -n "__fish_seen_subcommand_from record" -l duration -x -d 'stop after this long'
complete -c harbor -n "__fish_seen_subcommand_from replay" -l speed -x -d 'recorded seconds per second'
complete -c harbor -n "__fish_seen_subcommand_from record replay" -F
complete -c harbor -n "__fish_seen_subcommand_from config" -l init -d 'create the settings file'
complete -c harbor -n "__fish_seen_subcommand_from completion" -a 'bash zsh fish'
complete -c harbor -l config -r -F -d 'settings file'
`
