# Bibliothèque commune des scripts qui agissent sur le cluster nexus. À charger par « . deploy/lib/nexus.sh ».
#
# Un script ne parle au cluster que par kc (nexusctl) et hm (nexushelm), avec l'accès nommé par NEXUS_ACCESS :
#
#   need_access <nom> <durée> <raison> <options de nexusadm grant request>...
#
# demande cet accès (une fenêtre de confirmation s'ouvre), le pose dans NEXUS_ACCESS et le révoque quand le script se
# termine, en succès comme en échec. Quand NEXUS_ACCESS est déjà posé par l'appelant, need_access ne demande ni ne
# révoque rien : plusieurs scripts s'enchaînent ainsi sous un seul accès. Un script qui ne fait que lire pose
# NEXUS_ACCESS=read et n'appelle pas need_access.
#
# Un script qui installe son propre « trap … EXIT » y appelle release_access.

fail() {
  echo "$1" >&2
  exit 1
}

kc() { nexusctl --nexusconfig "${NEXUS_ACCESS:?NEXUS_ACCESS manque : appelez need_access}" "$@"; }
hm() { nexushelm --nexusconfig "${NEXUS_ACCESS:?NEXUS_ACCESS manque : appelez need_access}" "$@"; }

release_access() {
  [ -n "${NEXUS_ACCESS_OWNED:-}" ] || return 0
  NEXUS_ACCESS_OWNED=
  nexusadm grant revoke "$NEXUS_ACCESS" >&2 || echo "L'accès « $NEXUS_ACCESS » n'a pas pu être révoqué : lancez nexusadm grant revoke $NEXUS_ACCESS." >&2
}

need_access() {
  [ -z "${NEXUS_ACCESS:-}" ] || return 0
  nexus_access_name=$1 nexus_access_duration=$2 nexus_access_reason=$3
  shift 3
  echo "Demande de l'accès « $nexus_access_name » : regardez la fenêtre de confirmation." >&2
  nexus_access_code=0
  nexusadm grant request "$nexus_access_name" --duration "$nexus_access_duration" --holder "${NEXUS_HOLDER:-script}" \
    --reason "$nexus_access_reason" "$@" >&2 || nexus_access_code=$?
  case $nexus_access_code in
    0) ;;
    3) fail "Accès « $nexus_access_name » refusé dans la fenêtre de confirmation : rien n'a été modifié." ;;
    *) fail "L'accès « $nexus_access_name » n'a pas pu être demandé (code $nexus_access_code) : rien n'a été modifié." ;;
  esac
  NEXUS_ACCESS=$nexus_access_name
  NEXUS_ACCESS_OWNED=1
  trap release_access EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
}
