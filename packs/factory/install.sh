#!/usr/bin/env bash
# Installe le pack factory : workflows, scripts et prompts dans le dossier global de la configuration d'AWF, et le skill
# factory-orchestrator dans le dossier des skills de l'utilisateur.
#
#   install.sh [--yes]
#
# Sans --yes, les écarts avec ce qui est déjà installé sont montrés puis confirmés au terminal ; hors terminal, le script
# s'arrête et demande --yes. Variables : XDG_CONFIG_HOME (par défaut ~/.config), FACTORY_SKILLS_DIR (par défaut
# ~/.claude/skills), AWF_BIN (par défaut awf). Retrait : supprimer les fichiers listés dans factory-installed.txt.
set -u

here=$(dirname "$(readlink -f "$0")")
awf=${AWF_BIN:-awf}
config="${XDG_CONFIG_HOME:-$HOME/.config}/awf"
skills="${FACTORY_SKILLS_DIR:-$HOME/.claude/skills}/factory-orchestrator"
yes=false
[[ ${1:-} == --yes ]] && yes=true

fail() { echo "$1" >&2; exit 1; }

# Version d'AWF : au moins awf_min du fichier VERSION.
awf_min=$(sed -n 's/^awf_min=//p' "$here/VERSION")
# awf 0.11.0 a la commande `version`, awf 0.11.7 l'option `--version` (et plus de commande) : on essaie les deux.
awf_now=$({ "$awf" --version 2>&1 || "$awf" version 2>&1; } | sed -n 's/^awf version //p; s/^version[: ]*//p' | head -n1)
[[ -n $awf_now ]] || fail "La version d'awf est introuvable : vérifiez que la commande awf est installée."
if [[ $(printf '%s\n%s\n' "$awf_min" "$awf_now" | sort -V | head -n1) != "$awf_min" ]]; then
  fail "awf $awf_now est trop ancien : le pack factory demande awf $awf_min ou plus. Mettez awf à jour, puis relancez."
fi

# Fichiers à installer : destination relative à la racine de destination → source.
declare -A source_of
declare -a order
add() { source_of["$1"]=$2; order+=("$1"); }
for dir in workflows scripts prompts; do
  while IFS= read -r file; do
    case $file in *.test.mts|*/pack-env.mts) continue ;; esac
    add "$config/$dir/${file#"$here/$dir/"}" "$file"
  done < <(find "$here/$dir" -type f | sort)
done
add "$skills/SKILL.md" "$here/skill/SKILL.md"

changes=()
for dest in "${order[@]}"; do
  src=${source_of[$dest]}
  if [[ ! -e $dest ]]; then changes+=("$dest"); elif ! cmp -s "$src" "$dest"; then changes+=("$dest"); fi
done

if [[ ${#changes[@]} -eq 0 ]]; then
  echo "Rien à mettre à jour : le pack factory est déjà installé à l'identique."
  exit 0
fi

echo "Fichiers à écrire (${#changes[@]}) :"
for dest in "${changes[@]}"; do
  if [[ -e $dest ]]; then
    echo "  modifié : $dest"
    diff -u "$dest" "${source_of[$dest]}" | sed 's/^/    /' || true
  else
    echo "  nouveau : $dest"
  fi
done

if [[ $yes != true ]]; then
  [[ -t 0 ]] || fail "Hors terminal, l'installation demande --yes pour écrire ces fichiers."
  read -r -p "Écrire ces fichiers ? [o/N] " answer
  [[ $answer == o || $answer == O ]] || fail "Installation annulée : rien n'a été écrit."
fi

for dest in "${changes[@]}"; do
  mkdir -p "$(dirname "$dest")"
  cp -p "${source_of[$dest]}" "$dest"
done
mkdir -p "$config"
for dest in "${order[@]}"; do echo "${dest#"$config"/}"; done >"$config/factory-installed.txt"
echo "Pack factory $(sed -n 's/^version=//p' "$here/VERSION") installé : ${#changes[@]} fichier(s) écrit(s)."
