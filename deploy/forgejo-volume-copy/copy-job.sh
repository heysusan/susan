#!/usr/bin/env bash
# Copies one Forgejo volume to the other (design D7 of the change forgejo-replicated-storage).
#
#   copy-job.sh <source-claim> <target-claim>   prints the manifest of the copy Job
#   copy-job.sh --local <src-dir> <dst-dir>      runs copy_volume then verify_copy on two local directories
#   copy-job.sh --verify <src-dir> <dst-dir>     runs verify_copy alone
#
# Pipe the manifest to: nexusctl --nexusconfig forge-volume -n nexus-forge create -f -
set -euo pipefail

IMAGE='debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e'

# Moves the former content of the target aside, then copies the source into the target.
# Nothing is deleted. Never call it on the left of && or ||: bash turns off -e inside it there.
copy_volume() {
    local src=$1 dst=$2 d
    du -sh "$src"
    if [[ -n $(find "$dst" -mindepth 1 -maxdepth 1 ! -name lost+found ! -name '.before-copy-*') ]]; then
        d="$dst/.before-copy-$(date -u +%Y%m%dT%H%M%SZ)"
        mkdir "$d"
        find "$dst" -mindepth 1 -maxdepth 1 ! -name lost+found ! -name '.before-copy-*' -exec mv -t "$d/" {} +
        echo "target content moved to $d"
    fi
    # One cp for every top-level entry, so hard links across entries stay links.
    find "$src" -mindepth 1 -maxdepth 1 ! -name lost+found ! -name '.before-copy-*' -exec cp -a -t "$dst/" {} +
}

# Compares the listings (owners, modes, sizes, link counts, times) and the content of both trees.
verify_copy() {
    local src=$1 dst=$2 root out
    local listings=()
    for root in "$src" "$dst"; do
        listings+=("$( (cd "$root" && find . -mindepth 1 \( -name lost+found -o -name '.before-copy-*' \) -prune -o ! -type d -printf '%y %P %U:%G %m %s %n %T@ %l\n') | LC_ALL=C sort
(cd "$root" && find . -mindepth 1 \( -name lost+found -o -name '.before-copy-*' \) -prune -o -type d -printf '%y %P %U:%G %m %T@\n') | LC_ALL=C sort)")
    done
    if out=$( {
        diff -u <(printf '%s\n' "${listings[0]}") <(printf '%s\n' "${listings[1]}") &&
            diff -r --no-dereference -x lost+found -x '.before-copy-*' "$src" "$dst"
    } 2>&1); then
        echo "copy verified"
        return 0
    fi
    echo "copy differs:"
    printf '%s\n' "$out"
    return 1
}

usage() {
    echo 'usage: copy-job.sh forgejo-data forgejo-data-replicated | forgejo-data-replicated forgejo-data | forgejo-data-replicated forgejo-data-rehearsal | --local <src-dir> <dst-dir> | --verify <src-dir> <dst-dir>' >&2
    exit 2
}

if [[ $# -eq 3 && $1 == --local ]]; then
    copy_volume "$2" "$3"
    verify_copy "$2" "$3"
    exit 0
fi
if [[ $# -eq 3 && $1 == --verify ]]; then
    verify_copy "$2" "$3"
    exit 0
fi
[[ $# -eq 2 ]] || usage
case "$1 $2" in
    'forgejo-data forgejo-data-replicated') suffix=to-replicated ;;
    'forgejo-data-replicated forgejo-data') suffix=to-hostpath ;;
    'forgejo-data-replicated forgejo-data-rehearsal') suffix=rehearsal ;;
    *) usage ;;
esac

if [[ $suffix == rehearsal ]]; then
    cat <<'EOF'
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: forgejo-data-rehearsal
  namespace: nexus-forge
spec:
  accessModes: [ReadWriteOnce]
  storageClassName: microk8s-hostpath
  resources:
    requests:
      storage: 10Gi
---
EOF
fi

# The container runs the same functions as --local, each call on its own line.
script=$(declare -f copy_volume verify_copy; printf '%s\n' 'copy_volume /src /dst' 'verify_copy /src /dst')

cat <<EOF
apiVersion: batch/v1
kind: Job
metadata:
  name: forgejo-volume-copy-$suffix
  namespace: nexus-forge
spec:
  backoffLimit: 0
  template:
    spec:
      restartPolicy: Never
      automountServiceAccountToken: false
      nodeSelector:
        node.longhorn.io/create-default-disk: "true"
      containers:
        - name: copy
          image: $IMAGE
          securityContext:
            runAsUser: 0
          command:
            - bash
            - -euo
            - pipefail
            - -c
            - |
$(printf '%s\n' "$script" | sed 's/^/              /')
          volumeMounts:
            - { name: src, mountPath: /src, readOnly: true }
            - { name: dst, mountPath: /dst }
      volumes:
        - name: src
          persistentVolumeClaim: { claimName: $1, readOnly: true }
        - name: dst
          persistentVolumeClaim: { claimName: $2 }
EOF
