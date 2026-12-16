#!/bin/sh

set -eu
if (set -o pipefail) 2>/dev/null; then set -o pipefail; fi

mkdir -p ./tmp-swagger-gen
cd proto
proto_dirs=$(find ./heimdallv2 -path -prune -o -name '*.proto' -print0 | xargs -0 -n1 dirname | sort | uniq)
for dir in $proto_dirs; do
  # generate swagger files (filter query files)
query_file=$(find "${dir}" -maxdepth 1 \( -name 'query.proto' -o -name 'service.proto' \))
  if [ -n "$query_file" ]; then
    buf generate --template buf.gen.swagger.yaml "$query_file"
  fi
done

cd ..
# combine swagger files
# uses nodejs package `swagger-combine`.
# all the individual swagger files need to be configured in `config.json` for merging
swagger-combine ./client/docs/config.json -o ./client/docs/swagger-ui/swagger.yaml -f yaml --continueOnConflictingPaths true --includeDefinitions true

# clean swagger files
rm -rf ./tmp-swagger-gen
