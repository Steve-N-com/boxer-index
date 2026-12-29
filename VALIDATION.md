# Validation

Checks completed in the development workspace:

- Go 1.24.4 compilation and go vet.
- Unit tests for name normalization, exact identity matching, candidate ambiguity, CSV import, authorised HTTP adapter and authentication / CSRF protection.
- Live PostgreSQL 16.2 integration tests: independent source catalogue, cross-source identity matching, one-generation ancestor limit, unlimited ancestors, direct offspring, ancestry of offspring, unrelated dogs excluded, repeat indexing without duplicate canonical dogs, conflicting identity and invalid parentage.
- Live HTTP smoke test: embedded HTML and JavaScript served, file import, configure root, persistent worker traversal, indexed dog search, dog detail, parent and offspring responses.
- Headless Chromium browser test against the running Go app and PostgreSQL: import demo JSON from UI, configure root, wait for background indexing, verify exactly four indexed dogs, search the dog list, navigate to the pedigree detail, verify links to a parent and offspring. No page JavaScript errors observed. Overview and details screenshots were visually inspected.
- JavaScript syntax validation and YAML parsing of Compose, Swarm stack and CI.

Not run: Docker image build or live Docker Swarm/Traefik deployment (Docker is absent in this workspace). The included GitHub Actions workflow is configured to run Go tests with PostgreSQL 17 and a Docker build. No live external registry was accessed. The demo records are fictional.
