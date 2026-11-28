"""Toolchain definitions and repository rules for docker-compose integration."""

load("//tools/rules/docker_compose/toolchains:docker_compose_toolchain.bzl", _docker_compose_toolchain = "docker_compose_toolchain")
load("//tools/rules/docker_compose/toolchains/docker_compose:toolchain.bzl", _docker_compose_declare_toolchain_chunk = "DECLARE_TOOLCHAIN_CHUNK")

platforms = {
    "linux_amd64": {
        "exec_compatible_with": [
            "@platforms//os:linux",
            "@platforms//cpu:x86_64",
        ],
        "target_compatible_with": [
            "@platforms//os:linux",
            "@platforms//cpu:x86_64",
        ],
    },
    "linux_arm64": {
        "exec_compatible_with": [
            "@platforms//os:linux",
            "@platforms//cpu:arm64",
        ],
        "target_compatible_with": [
            "@platforms//os:linux",
            "@platforms//cpu:arm64",
        ],
    },
    "darwin_amd64": {
        "exec_compatible_with": [
            "@platforms//os:osx",
            "@platforms//cpu:x86_64",
        ],
        "target_compatible_with": [
            "@platforms//os:osx",
            "@platforms//cpu:x86_64",
        ],
    },
    "darwin_arm64": {
        "exec_compatible_with": [
            "@platforms//os:osx",
            "@platforms//cpu:aarch64",
        ],
        "target_compatible_with": [
            "@platforms//os:osx",
            "@platforms//cpu:aarch64",
        ],
    },
}

docker_compose_toolchain = _docker_compose_toolchain

def _docker_compose_toolchains_impl(ctx):
    content = """
load("@openaws//tools/rules/docker_compose:toolchains.bzl", "platforms")
load("@openaws//tools/rules/docker_compose:toolchains.bzl", "docker_compose_toolchain")

package(default_visibility = ["//visibility:public"])
    """

    for repo in ctx.attr.docker_compose_repos:
        chunk = _docker_compose_declare_toolchain_chunk.format(
            toolchain_repo = repo,
            os = ctx.attr.os,
            arch = ctx.attr.arch,
        )
        content += chunk

    ctx.file("BUILD.bazel", content, executable = False)

docker_compose_toolchains = repository_rule(
    implementation = _docker_compose_toolchains_impl,
    attrs = {
        "docker_compose_repos": attr.string_list(mandatory = True),
        "os": attr.string(mandatory = True),
        "arch": attr.string(mandatory = True),
    },
)
