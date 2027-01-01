require "date"
require "yaml"

message = STDIN.read.gsub("\r\n", "\n")
metadata = message[/^---\n.*?^\.\.\.$/m] or abort "Missing Dependabot metadata"
dependencies = YAML.safe_load(metadata, permitted_classes: [Date, Time]).fetch("updated-dependencies")
abort "Empty dependency list" if dependencies.empty?

# Match fetch-metadata's per-name order, even for entries with an explicit type.
ranges = Hash.new { |hash, name| hash[name] = [] }
message.each_line do |line|
  match = line.match(/^Updates `(\S+)` (?:from \S+ )?to \S+$/)
  ranges[match[1]] << line if match
end
types = dependencies.map do |dependency|
  range = ranges[dependency.fetch("dependency-name")].shift
  type = dependency["update-type"]
  unless type
    if dependencies.size == 1
      range ||= message[/^Bumps .+ from .+$/]
      range ||= message.lines.first[/\b[Uu]pdate .+ requirement from .+$/]
    end
    versions = range && range.match(/ from \S*? ?v?(\d+)\b\S* to \S*? ?v?(\d+)\b/)
    abort "Missing version range" unless versions
    # Both patch and minor bumps use the same release label.
    type = versions[1] == versions[2] ? "version-update:semver-patch" : "version-update:semver-major"
  end
  abort "Unknown update type" unless %w[version-update:semver-major version-update:semver-minor version-update:semver-patch].include?(type)
  type
end
puts types.include?("version-update:semver-major") ? "version-update:semver-major" : types.first
