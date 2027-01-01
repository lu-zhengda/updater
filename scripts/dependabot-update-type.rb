require "date"
require "yaml"

message = STDIN.read.gsub("\r\n", "\n")
metadata = message[/^---\n.*?^\.\.\.$/m] or abort "Missing Dependabot metadata"
dependencies = YAML.safe_load(metadata, permitted_classes: [Date, Time]).fetch("updated-dependencies")
abort "Empty dependency list" if dependencies.empty?

# Security updates may omit update-type. Match each grouped range by package.
types = dependencies.map do |dependency|
  type = dependency["update-type"]
  unless type
    name = Regexp.escape(dependency.fetch("dependency-name"))
    range = message[/^Updates `#{name}` from .+$/]
    range ||= message[/^(?:Bumps .+|[Uu]pdate .+ requirement) from .+$/] if dependencies.size == 1
    versions = range && range.match(/ from [~^>= ]*v?(\d+)\b\S* to [~^>= ]*v?(\d+)\b/)
    abort "Missing version range" unless versions
    # Both patch and minor bumps use the same release label.
    type = versions[1] == versions[2] ? "version-update:semver-patch" : "version-update:semver-major"
  end
  abort "Unknown update type" unless %w[version-update:semver-major version-update:semver-minor version-update:semver-patch].include?(type)
  type
end
puts types.include?("version-update:semver-major") ? "version-update:semver-major" : types.first
