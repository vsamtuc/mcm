# Load with: source <(mcmctl completion bash)
# All suggestions are local. Never execute the command being completed.
_mcmctl_files() {
    local path
    compopt -o filenames 2>/dev/null || :
    while IFS= read -r path; do
        COMPREPLY+=("$path")
    done < <(compgen -f -- "$1")
    if [[ -z $1 || $1 == - ]]; then
        COMPREPLY+=(-)
    fi
}

_mcmctl() {
    local IFS=' '
    local cur=${COMP_WORDS[COMP_CWORD]} word prev='' choices='' used=' '
    local -a args=()
    local i n=0 first=0
    COMPREPLY=()

    # Bash splits URLs and NAME=SET bindings at word breaks. Rejoin the
    # completed tokens without evaluating any shell input.
    for ((i=1; i<COMP_CWORD; i++)); do
        word=${COMP_WORDS[i]}
        if ((n)) && [[ $word == : || $word == = || $prev == : || $prev == = ]]; then
            args[n-1]+=$word
        else
            args[n]=$word
            n=$((n+1))
        fi
        prev=$word
    done

    # Go flag sets accept both --option value and --option=value.
    # After an equals sign Readline replaces only the value.
    if ((n)) && [[ $prev == = ]]; then
        args[n-1]=${args[n-1]%=}
    elif [[ $cur == = ]]; then
        cur=''
    fi

    # Global options must precede the command.
    while ((first < n)); do
        case ${args[first]} in
            --home|--url|--context|--course) used+="$word "; first=$((first+2)) ;;
            --home=*|--url=*|--context=*|--course=*) used+="${word%%=*} "; first=$((first+1)) ;;
            --json|--json=*) used+='--json '; first=$((first+1)) ;;
            --version|--help|-h) return 0 ;;
            --) first=$((first+1)); break ;;
            *) break ;;
        esac
    done
    ((first <= n)) || return 0
    args=("${args[@]:first}")
    n=$((n-first))

    local commands='completion config login token logout dashboard version health import course instructor enroll withdraw roster provisioner resource team user help' helping=0
    if [[ ${args[0]-} == help ]]; then
        helping=1
        args=("${args[@]:1}")
        n=$((n-1))
    fi
    local cmd=${args[0]-} sub=${args[1]-} start=0
    if ((n == 0)); then
        choices=$commands
        if ((helping)); then choices+=' all'
        elif [[ $prev != -- ]]; then choices+=' --home --url --context --course --json --version --help'; fi
    elif ((n == 1)); then
        case $cmd in
            completion) choices='bash' ;;
            config) choices='get-contexts use-context set-course' ;;
            version) if ((!helping)); then choices='--server'; fi ;;
            import) ((helping)) && return 0; _mcmctl_files "$cur"; return 0 ;;
            course) choices='list get mine available create update activate deactivate password delete export' ;;
            instructor) choices='add remove' ;;
            roster) choices='list add remove' ;;
            provisioner) choices='types list get health create update remove export' ;;
            resource) choices='provisioners classes sets grants kubeconfig secrets acquire release-all release remove-set rename-set schema create-set' ;;
            team) choices='list get create update invitations invite cancel accept decline leave add remove rename ready unready approve reject finalize replace disband acquire release' ;;
            user) choices='get grant revoke' ;;
        esac
    fi

    # Positional choices and the first valid option position for each command.
    if [[ $cmd == team && $sub == invitations ]]; then
        if ((n == 2)); then choices='list mine'; fi
    elif ((!helping)); then
        case "$cmd $sub" in
            'login '*) start=1; choices='--device --offline --context --issuer --client-id' ;;
            'logout '*) start=1; choices='--context' ;;
            'config set-course') if ((n == 2)); then choices='--clear'; fi ;;
            'enroll '*) if ((n == 1)); then choices='--password-stdin'; fi ;;
            'course create' | 'course update')
                start=2
                choices='--code --title --term --deadline --team-policy --min-team-size --max-team-size --team-lock'
                if [[ $sub == create ]]; then
                    choices+=' --password --password-stdin'
                fi ;;
            'course password') if ((n == 2)); then choices='--show --password-stdin --clear'; fi ;;
            'course delete' | 'resource release-all') if ((n == 2)); then choices='--yes'; fi ;;
            'provisioner remove')
                if ((n == 3)); then choices='--yes'; fi ;;
            'instructor add') if ((n == 3)); then choices='primary assistant'; fi ;;
            'roster list') if ((n == 2)); then choices='--unassigned'; fi ;;
            'provisioner create')
                if ((n == 2)); then choices='demo kubernetes kubernetes-local'
                else start=4; choices='--spec'; fi ;;
            'provisioner update') start=3; choices='--name --spec' ;;
            'resource schema') if ((n == 3)); then choices='set resource status secrets'; fi ;;
            'resource create-set')
                start=3
                choices='--name --owner --depends --provisioner --expires-at --limit --spec' ;;
            'resource acquire') if ((n == 3)); then choices='--for'; fi ;;
            'resource release' | 'resource remove-set') start=3; choices='--cascade --yes' ;;
            'team release') start=3; if [[ ${args[3]-} =~ ^[0-9]+$ ]]; then start=4; fi; choices='--cascade --yes' ;;
            'team disband') if ((n == 3)); then choices='--yes'; fi ;;
            'team update') start=3; choices='--min-size --max-size --clear-min-size --clear-max-size' ;;
            'team list') start=2; choices='--status' ;;
            'user grant') if ((n == 3)); then choices='student professor admin'; fi ;;
            'user revoke') if ((n == 3)); then choices='professor admin'; fi ;;
        esac
    fi

    if ((start)); then
        ((n >= start)) || return 0
        for ((i=start; i<n; i++)); do
            word=${args[i]}
            if [[ $word != --depends ]]; then used+=" ${word%%=*} "; fi
            case $word in
                --clear-min-size|--clear-max-size) used+=" --${word#--clear-} "; continue ;;
                --min-size|--max-size) used+=" --clear-${word#--} " ;;
                --password|--password-stdin) used+='--password --password-stdin '; continue ;;
                --yes|--cascade|--device|--offline|--*=*) continue ;;
            esac
            # All other options consume exactly one argument.
            i=$((i+1))
            if ((i == n)); then
                case $word in
                    --spec) _mcmctl_files "$cur"; return 0 ;;
                    --team-policy) choices='student approval instructor' ;;
                    --team-lock) choices=''; if [[ $sub == update ]]; then choices='none'; fi ;;
                    --status) choices='forming pending finalized disbanded' ;;
                    --owner) choices='team student student-in-team' ;;
                    *) choices='' ;;
                esac
            fi
        done
    fi
    for word in $choices; do
        if [[ $word == "$cur"* && $used != *" $word "* ]]; then
            COMPREPLY+=("$word")
        fi
    done
    return 0
}
# A path-specific completion takes precedence over the bare command name.
complete -F _mcmctl mcmctl ./mcmctl bin/mcmctl ./bin/mcmctl
if [[ -x $PWD/bin/mcmctl ]]; then
    complete -F _mcmctl "$PWD/bin/mcmctl"
fi
