# Security policy

## Report a vulnerability

Please report it privately. Don't open a public issue or PR.

Use GitHub's private vulnerability reporting: open the **Security** tab of this repository and choose **Report a vulnerability**. Only the maintainers can see the report.

Include:

- What the problem is and which version or commit it affects.
- Steps to reproduce it.
- What an attacker could do with it.

## What to expect

Minimill is an early version. We will read your report, tell you whether we can reproduce it, and keep you updated until it is fixed. We will credit you in the fix, unless you prefer not to be named.

## Scope

Minimill runs on your own machine, for one person. Reports about these are most useful:

- Ways that untrusted input, such as ticket text, can make an agent or Minimill act outside its own git clone.
- Leaks of credentials or tokens.
- Ways to reach the local API or GUI without its login.
