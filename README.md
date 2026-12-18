# heimdall-v2

Consensus client of the Polygon PoS chain,
using forks of [cometBFT](https://github.com/0xPolygon/cometBFT) and [cosmos-sdk](https://github.com/0xPolygon/cosmos-sdk).

## Pre-requisites

Install Go 1.26.12 or later (see `go.mod`), Make and a C compiler.

## Build
```bash 
make build
```
This produces `./build/heimdalld`. Use `make install` to install it on your Go binary path.

## Initialize heimdall
```bash 
./build/heimdalld init local --chain-id=heimdall-local --home ./data
./build/heimdalld version --long --home ./data
```
This creates a local node named `local` in `./data`. Set the chain ID explicitly. Omitting it generates a random test chain ID. The default home without `--home` is `/var/lib/heimdall`.

For Amoy or mainnet use `heimdallv2-80002` or `heimdallv2-137`, respectively, with the corresponding network genesis and configuration.

## Run heimdall
```bash 
./build/heimdalld start --home ./data
```

## Development checks

Use `make lint` to lint the whole tree, or `make lint NEW_FROM_REV=origin/develop` to report only what a branch adds. Run a package sample with `make test TEST_PACKAGES=./x/topup/simulation`. To regenerate protobuf bindings, Swagger and mocks, run `make proto-all mock` with Docker running.

## How to use the keyring

Instructions on how to import your validator private key into the keyring and use it to sign transactions.

Get your `base64` encoded private key from:  
`/var/lib/heimdall/config/priv_validator_key.json`

Convert the `base64` encoded key to the hex encoded key:  
`echo "<PRIVATE_KEY_BASE64_ENCODED>" | base64 -d | xxd -p -c 256`

Import the `hex` encoded key to your keyring:  
`heimdalld keys import-hex <KEY_NAME> <PRIVATE_KEY_HEX_ENCODED> --home <HOME_DIR_PATH>`

When you first import a key into the keyring, you will be prompted for a password, which will be used every time you sign a transaction.

When running a `tx` command, specify the `--from` argument, by using the name of the key you have set above. Example:  
`heimdalld tx gov vote 1 yes --from <KEY_NAME>`
