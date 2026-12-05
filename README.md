# Hub CTL (`hubctl`)

`hubctl` (formerly `hub`) is a stack composition and lifecycle management tool for deploying interdependent software and infrastructure components described by YAML manifests.

## Quick Usage

```shell
hubctl elaborate hub.yaml params.yaml -o hub.yaml.elaborate
hubctl deploy hub.yaml.elaborate -e NAME=stage
hubctl explain hub.yaml.state
hubctl state param ls -m hub.yaml.elaborate --obsolete hub.yaml.state
hubctl state migrate hub.yaml.elaborate hub.yaml.state
hubctl version
hubctl help
```

## Extensions

Optionally, install `hubctl-extensions`:

```shell
hubctl extensions install
```

`hubctl-extensions` requires `jq` and `yq` (v4).
Optionally install Node.js and NPM for `hubctl pull`, and cloud/Kubernetes CLIs (`aws`, `az`, `gcloud`, `kubectl`, `eksctl`, `helm`, `terraform`) as required by your components.

## Development

### Build

```shell
make
```

Or directly with `go`:

```shell
go build -o bin/$(go env GOOS)/hubctl github.com/arkadijs/hubctl/cmd/hubctl
```

### Test & Vet

```shell
make test
make vet
```

### Clean up

```shell
make clean
```

## Documentation

Full documentation is maintained in the companion wiki (`../hubctl.wiki`), alongside architecture notes in [AGENTS.md](AGENTS.md), [FINDINGS.md](FINDINGS.md), and [PLAN.md](PLAN.md).
