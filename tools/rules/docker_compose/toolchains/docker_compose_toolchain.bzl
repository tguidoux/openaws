"""
This module defines the Docker Compose toolchain provider and rule for Bazel.
"""

DockerComposeInfo = provider(
    doc = "Docker Compose toolchain",
    fields = {
        "docker_compose": "Docker Compose executable binary",
        "deps": "Dependencies of the Docker Compose toolchain",
    },
)

def _docker_compose_toolchain_impl(ctx):
    toolchain_info = platform_common.ToolchainInfo(
        info = DockerComposeInfo(
            docker_compose = ctx.attr.docker_compose,
            deps = [ctx.attr.docker_compose],
        ),
    )

    return [toolchain_info]

docker_compose_toolchain = rule(
    implementation = _docker_compose_toolchain_impl,
    attrs = {
        "docker_compose": attr.label(
            allow_single_file = True,
            executable = True,
            cfg = "target",
        ),
        "deps": attr.label_list(
            allow_files = True,
            cfg = "target",
        ),
    },
)
