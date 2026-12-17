# Security policy

The first release is in development. Please identify the exact commit or
module version you tested.

## Report a vulnerability

Use **Security → Report a vulnerability** on the GitHub repository when
[private reporting](https://docs.github.com/en/code-security/security-advisories/guidance-on-reporting-and-writing-information-about-vulnerabilities/privately-reporting-a-security-vulnerability)
is available. If the button is missing, open an issue asking the maintainer
for a private channel. Keep the issue limited to that request.

In the private report, include the affected version, prerequisites, impact
and a minimal reproduction using synthetic data. Remove credentials, tokens,
customer records, connection strings and absolute paths. Please keep details
out of public issues and pull requests while the report is being assessed.

## Operating the importer

- Authorize access before staging or reopening data. Derive the scope from
  trusted application state. Keep run and report IDs within that scope.
- Limit stream size, columns and rows for uploads. Configure source timeouts.
- Staging stores every parsed column, including fields omitted from a profile.
  Restrict database access, avoid logging raw rows and set a retention period
  appropriate to the data. Schedule `importer:prune` for expired runs.
- Review [storage and upgrades](README.md#storage-retention-and-upgrades)
  before cleaning up an interrupted worker.
