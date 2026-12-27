const numeric = "(?:0|[1-9][0-9]*)";
const identifier = "(?:0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)";
const semver = new RegExp(String.raw`^${numeric}\.${numeric}\.${numeric}(?:-${identifier}(?:\.${identifier})*)?(?:\+[0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*)?$`);

export function releaseVersion(rawVersion) {
  const version = rawVersion.replace(/^v/, "");
  if (!semver.test(version)) throw new Error("Use a semantic version such as v0.2.0 or v0.2.0-rc.1.");
  return version;
}
