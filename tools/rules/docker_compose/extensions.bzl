"""Module for setting up Docker Compose toolchains using Bazel http_file rules."""

load("//tools/rules/docker_compose:toolchains.bzl", "docker_compose_toolchains")
load("//tools/rules/docker_compose:utils.bzl", "detect_host_platform_in_rule", "repo_name")
load("//tools/rules/docker_compose/toolchains/docker_compose:toolchain.bzl", "docker_compose_download")

def _docker_compose(ctx):
    host_detected_os, host_detected_arch = detect_host_platform_in_rule(ctx)

    dc_toolchains = []

    for module in ctx.modules:
        for index, version_tag in enumerate(module.tags.setup):
            docker_compose_repo_name = repo_name(
                module = module,
                tool = "docker_compose",
                index = index,
                suffix = "_{}_{}".format(host_detected_os, host_detected_arch),
            )

            dc_toolchains.append(docker_compose_repo_name)

            docker_compose_download(
                name = docker_compose_repo_name,
                version = version_tag.version,
                os = host_detected_os,
                arch = host_detected_arch,
            )

    docker_compose_toolchains(
        name = "docker_compose_toolchains",
        docker_compose_repos = dc_toolchains,
        os = host_detected_os,
        arch = host_detected_arch,
    )

_docker_compose_tag = tag_class(
    attrs = {
        "version": attr.string(mandatory = True),
    },
)

docker_compose = module_extension(
    implementation = _docker_compose,
    tag_classes = {
        "setup": _docker_compose_tag,
    },
    os_dependent = True,
    arch_dependent = True,
)
