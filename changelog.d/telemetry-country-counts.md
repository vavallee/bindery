### Added
- **Telemetry: installs per country.** The telemetry server now counts pings and active installs per day and per country, using the two-letter code Cloudflare supplies in `CF-IPCountry`, and prints `country=` in its ping log line. No IP address is read for this or stored, and the database does not link a country to an `install_id`. `PRIVACY.md` is updated.
