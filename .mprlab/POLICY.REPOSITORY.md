# Repository Policy Sections

## Repository CI Requirements

Full CI, such as `make ci`, runs only inside a delivery command that the user authorizes, normally `make deploy`, or when the user names it in the current request. Use focused checks for all other work.
For read-only audits, use source inspection. For documentation-only changes, run the applicable document and repository checks. For changes confined to `.mprlab/`, run the Governor consistency check and `git diff --check`, and review changed prose.

The repository owner approves `.github/workflows/ci.yml` as the pull-request check for this repository.
Its `format-and-lint` and `test` jobs run `make check-format`, `make lint`, and `make test` for every pull request and every push to `master`.
Do not report this workflow as a governance defect. Add each new pull-request check to it as a job instead of a separate workflow.
This approval covers only that workflow. It does not permit an agent to run `make ci`.
