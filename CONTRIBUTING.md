# Contributing to OpsVision

Thanks for helping out. Please follow the basics below.

## Running tests

Use the root Makefile:

```sh
make test       # run all tests
make lint       # run linters
make denylist   # run the name guard (see below)
```

## Commits

Use [Conventional Commits](https://www.conventionalcommits.org/), for example
`feat: add monthly close endpoint` or `fix: correct rollup rounding`.

## Data and names

Never commit real company data, customer names, or confidential figures. Use
synthetic fixtures with fictional names (for example, "Contoso Widgets").

`make denylist` scans tracked files for terms listed in `$OPSVISION_DENYLIST`
or an untracked `.denylist` file. Run it before each push.

The Name guard workflow runs the same check on every push. It reads the
`OPSVISION_DENYLIST` repository secret, one term per line. In CI it prints only
a generic failure, so run `make denylist` locally to see the matches. Until the
secret exists, the run page shows the scan job as skipped, not passed.

The Name guard runs after the push, so a red result means the term is already
public in that commit, and a follow-up commit does not remove it. Running
`make denylist` before each push is the main control; the Name guard is the
backstop.

The Name guard runs only on pushes to this repository, so it never scans a
fork's branch. Run `make denylist` on a fork's branch before you merge it.

Do not make this check required while you accept pull requests from forks,
because they never get it. Branch protection also counts a skipped required
check as passed, so add the secret first.

## Conduct

By participating you agree to the [Code of Conduct](CODE_OF_CONDUCT.md).
