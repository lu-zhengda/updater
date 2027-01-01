require "yaml"

message = STDIN.read
metadata = message[/^---\n.*?^\.\.\.$/m] or abort "Missing Dependabot metadata"
dependencies = YAML.safe_load(metadata).fetch("updated-dependencies")
types = dependencies.map do |dependency|
  type = dependency["update-type"]
  # Security fixes can omit update-type on a single dependency bump.
  if !type && dependencies.size == 1
    versions = message.match(/^Bumps .* from v?(\d+)\.[^ ]+ to v?(\d+)\.[^ ]+\.$/)
    abort "Missing version range" unless versions
    type = versions[1] == versions[2] ? "version-update:semver-patch" : "version-update:semver-major"
  end
  abort "Unknown update type" unless %w[version-update:semver-major version-update:semver-minor version-update:semver-patch].include?(type)
  type
end
abort "Empty dependency list" if types.empty?
puts types.include?("version-update:semver-major") ? "version-update:semver-major" : types.first
