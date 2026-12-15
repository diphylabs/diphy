# Security policy

Diphy Labs runs on stations people keep at home, often reachable from their network and sometimes from the internet. If you find a way to get past its sign-in, read what it records, run code on a station or reach a radio you should not, please tell us privately first.

## Reporting a vulnerability

Report it through GitHub's private vulnerability reporting: **[Report a vulnerability](https://github.com/diphylabs/diphy/security/advisories/new)** (the Security tab, then "Report a vulnerability"). Only the maintainers see it.

Please don't open a public issue, pull request or discussion about it, or post it in Discord.

It helps to have:

- the version (the release tag, or the image tag and digest) and how the station is installed
- what an attacker can do, and what they need first (on the same network, signed in, a radio attached)
- the steps to reproduce it, or a proof of concept
- whether it is already known or published anywhere

## What happens next

Diphy Labs is maintained by volunteers, so these are targets, not guarantees:

| Step | Within |
|---|---|
| We confirm we received the report | 5 working days |
| We tell you whether we accept it, and how severe we judge it | 14 days |
| A fixed release, for a critical or high severity vulnerability | 30 days |
| A fixed release, for any other | the next release, 90 days at most |

We keep you informed until it is fixed, and we agree the disclosure date with you. By default we publish a GitHub security advisory, with a CVE when it warrants one, when the fixed release is out, and no later than 90 days after your report. If it is being exploited, we may publish sooner. We credit you in the advisory unless you would rather we didn't.

## Supported versions

Labs is before 1.0. Only the latest release gets security fixes; there are no backports. Update to the newest `vMAJOR.MINOR.PATCH` release to get them.

## Scope

In scope: the code in this repository, and the container images we publish from it (`ghcr.io/diphylabs/diphy/*`), including how they are configured.

The images also carry programs by other projects (dump1090-fa, AIS-catcher, rtl_433, OpenWebRX+, SoapySDR and others, listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)). A vulnerability in one of them is welcome here too, as it affects Labs: we update or patch the image, and help report it to that project. If you have already reported it upstream, tell us where.

Not in scope:

- findings that need someone already signed in to Labs, unless they reach more than Labs lets that person do (Labs has one role, and every account can run the station)
- what follows from running a station on a network you don't trust without a TLS proxy in front of it (Labs serves plain HTTP: see [Running a station](docs/install.md)), or with a weak password
- what is received over the air: decoding signals is what Labs is for
- reports from automated scanners with no proof that the finding can be exploited in Labs
- denial of service by flooding a station with traffic

## Safe harbour

We won't take legal action against research done in good faith under this policy: test only on stations you run yourself, don't access or keep other people's data, and give us a reasonable time to fix the problem before you publish it.

## How we keep Labs secure

Every pull request and release is checked for secrets, by static analysis and for known vulnerabilities in the code, its dependencies and every image; nothing with a high or critical finding is merged or released. Each release has the CycloneDX SBOM of every image attached, and every published image has a signed build provenance attestation, so you can check that it was built by our CI from the release's commit:

```bash
gh attestation verify oci://ghcr.io/diphylabs/diphy/labs:latest -R diphylabs/diphy
```

See [.security/README.md](.security/README.md).
