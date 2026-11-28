"""Repository rule and toolchain definitions for Docker Compose integration."""

load("//tools/rules/docker_compose:utils.bzl", "get_sha256sum")

def _download_impl(ctx):
    ctx.report_progress("Downloading docker-compose version {}".format(ctx.attr.version))

    # update arch amd64 to x86_64
    arch = ctx.attr.arch

    if ctx.attr.arch == "amd64":
        arch = "x86_64"

    if ctx.attr.arch == "arm64":
        arch = "aarch64"

    ctx.template(
        "BUILD",
        Label("//tools/rules/docker_compose/toolchains/docker_compose:BUILD.toolchain.tpl"),
        executable = False,
        substitutions = {
            "{version}": ctx.attr.version,
            "{os}": ctx.attr.os,
            "{arch}": arch,
        },
    )

    file = "docker-compose-{os}-{arch}".format(os = ctx.attr.os, arch = arch)

    url_template = "https://github.com/docker/compose/releases/download/v{version}/{file}"
    url = url_template.format(version = ctx.attr.version, file = file)

    url_sha256sums_template = "{url}.sha256"
    url_sha256sums = url_sha256sums_template.format(url = url)

    ctx.download(
        url = [url_sha256sums],
        output = "sha256sums",
    )

    data = ctx.read("sha256sums")
    sha256sum = get_sha256sum(data, file)
    if sha256sum == None or sha256sum == "":
        fail("Could not find sha256sum for file {}".format(file))

    res = ctx.download(
        url = url,
        sha256 = sha256sum,
        output = "docker-compose",
        executable = True,
    )

    if not res.success:
        fail("!failed to dl: ", url)

    return

docker_compose_download = repository_rule(
    implementation = _download_impl,
    attrs = {
        "version": attr.string(mandatory = True),
        "os": attr.string(mandatory = True),
        "arch": attr.string(mandatory = True),
    },
)

DECLARE_TOOLCHAIN_CHUNK = """
docker_compose_toolchain(
   name = "{toolchain_repo}_toolchain_impl",
   docker_compose = "@{toolchain_repo}//:runtime",
)

toolchain(
  name = "{toolchain_repo}_toolchain",
  exec_compatible_with = platforms["{os}_{arch}"]["exec_compatible_with"],
  target_compatible_with = platforms["{os}_{arch}"]["target_compatible_with"],
  toolchain = ":{toolchain_repo}_toolchain_impl",
  toolchain_type = "@openaws//tools/rules/docker_compose:docker_compose_toolchain_type",
  visibility = ["//visibility:public"],
)

alias(
    name = "docker_compose",
    actual = "@{toolchain_repo}//:runtime",
)
"""
