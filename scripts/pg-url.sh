#!/usr/bin/env bash
# Keep PostgreSQL URLs and passwords out of process arguments; libpq reads the PG* variables instead.

_pg_url_decoded=""

_pg_url_decode() {
  local input="$1" char hex
  local i=0 length=${#input}

  _pg_url_decoded=""
  while ((i < length)); do
    char="${input:i:1}"
    if [[ "$char" == "%" && $((i + 2)) -lt $length ]]; then
      hex="${input:i+1:2}"
      if [[ "$hex" =~ ^[[:xdigit:]]{2}$ ]]; then
        printf -v char '%b' "\\x$hex"
        _pg_url_decoded+="$char"
        i=$((i + 3))
        continue
      fi
    fi
    _pg_url_decoded+="$char"
    i=$((i + 1))
  done
}

pg_url_parse() {
  local prefix="$1" url="$2"
  local rest authority pathquery path query userinfo hostport
  local raw_user="" raw_password="" raw_host="" raw_port="" raw_database="" raw_sslmode=""
  local password_set=false
  local host_regex='^([^:]*)(:([0-9]+))?$'
  local ipv6_regex='^\[([^]]+)\](:([0-9]+))?$'

  case "$url" in
    postgres://*)
      rest="${url#postgres://}"
      ;;
    postgresql://*)
      rest="${url#postgresql://}"
      ;;
    *)
      return 2
      ;;
  esac

  if [[ "$rest" == */* ]]; then
    authority="${rest%%/*}"
    pathquery="${rest#*/}"
  else
    authority="$rest"
    pathquery=""
  fi

  path="$pathquery"
  query=""
  if [[ "$pathquery" == *\?* ]]; then
    path="${pathquery%%\?*}"
    query="${pathquery#*\?}"
  fi
  raw_database="$path"

  if [[ "$authority" == *@* ]]; then
    userinfo="${authority%%@*}"
    hostport="${authority#*@}"
  else
    userinfo=""
    hostport="$authority"
  fi

  if [[ "$userinfo" == *:* ]]; then
    raw_user="${userinfo%%:*}"
    raw_password="${userinfo#*:}"
    password_set=true
  else
    raw_user="$userinfo"
  fi

  if [[ "$hostport" == \[* ]]; then
    if [[ ! "$hostport" =~ $ipv6_regex ]]; then
      return 2
    fi
  elif [[ ! "$hostport" =~ $host_regex ]]; then
    return 2
  fi
  raw_host="${BASH_REMATCH[1]}"
  raw_port="${BASH_REMATCH[3]}"

  if [[ -n "$query" ]]; then
    local query_parts=() part
    IFS='&' read -r -a query_parts <<<"$query"
    for part in "${query_parts[@]}"; do
      case "$part" in
        sslmode=*)
          raw_sslmode="${part#sslmode=}"
          ;;
      esac
    done
  fi

  _pg_url_decode "$raw_host"
  printf -v "${prefix}_HOST" '%s' "$_pg_url_decoded"
  _pg_url_decode "$raw_port"
  printf -v "${prefix}_PORT" '%s' "$_pg_url_decoded"
  _pg_url_decode "$raw_user"
  printf -v "${prefix}_USER" '%s' "$_pg_url_decoded"
  _pg_url_decode "$raw_password"
  printf -v "${prefix}_PASSWORD" '%s' "$_pg_url_decoded"
  printf -v "${prefix}_PASSWORD_SET" '%s' "$password_set"
  _pg_url_decode "$raw_database"
  printf -v "${prefix}_DATABASE" '%s' "$_pg_url_decoded"
  _pg_url_decode "$raw_sslmode"
  printf -v "${prefix}_SSLMODE" '%s' "$_pg_url_decoded"
}

pg_url_export() {
  local prefix="$1"
  local host_var="${prefix}_HOST"
  local port_var="${prefix}_PORT"
  local user_var="${prefix}_USER"
  local password_var="${prefix}_PASSWORD"
  local password_set_var="${prefix}_PASSWORD_SET"
  local database_var="${prefix}_DATABASE"
  local sslmode_var="${prefix}_SSLMODE"

  if [[ -n "${!host_var}" ]]; then export PGHOST="${!host_var}"; fi
  if [[ -n "${!port_var}" ]]; then export PGPORT="${!port_var}"; fi
  if [[ -n "${!user_var}" ]]; then export PGUSER="${!user_var}"; fi
  if [[ "${!password_set_var}" == true ]]; then export PGPASSWORD="${!password_var}"; fi
  if [[ -n "${!database_var}" ]]; then export PGDATABASE="${!database_var}"; fi
  if [[ -n "${!sslmode_var}" ]]; then export PGSSLMODE="${!sslmode_var}"; fi
}

pg_url_exec() {
  local prefix="$1"
  shift
  (
    pg_url_export "$prefix"
    "$@"
  )
}
