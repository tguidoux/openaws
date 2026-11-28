"""Helpers for the docker_compose module extension (ported from tguidoux/source)."""

def detect_host_platform_in_rule(ctx):
    """
    Detects the host operating system and architecture. Only works in the context of a rule.

    Args:
        ctx: The context object with OS information.

    Returns:
        A tuple (os, arch) with normalized OS and architecture names.
    """
    os = ctx.os.name
    if os == "mac os x":
        os = "darwin"
    elif os.startswith("windows"):
        os = "windows"
    arch = ctx.os.arch
    if arch == "aarch64":
        arch = "arm64"
    elif arch == "x86_64":
        arch = "amd64"
    return os, arch

def repo_name(*, module, tool, index, suffix = ""):
    """
    Returns a repository name for a tool download.

    Generates a repository name for a tool download.
    Keep the version out of the repository name if possible to prevent unnecessary rebuilds when
    it changes.
    """
    return "{name}_{version}_download_{tool}_{index}{suffix}".format(
        # "main_" is not a valid module name and thus can't collide.
        name = module.name or "main_",
        version = module.version,
        tool = tool,
        index = index,
        suffix = suffix,
    )

def get_sha256sum(shasums, file):
    """Extract the sha256sum for a specified file from a shasums string.

    Args:
      shasums: A string containing sha256 checksums and filenames, one per line.
      file: The filename to search for in the shasums string.

    Returns:
      The sha256sum as a string if found, or None otherwise.
    """
    lines = shasums.splitlines()
    for line in lines:
        if not line.endswith(file):
            continue
        return line.split(" ")[0].strip()
    return None
