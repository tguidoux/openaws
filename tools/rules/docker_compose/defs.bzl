"""Starlark rules and implementation for running docker-compose up with Bazel."""

def _docker_compose_cmd_impl(ctx):
    """
    Runs docker-compose up for an application

    Args:
        name            : The name for this rule
        compose_files   : List of compose files to use for configuration. Files are
                          evaluated in order, each one overriding the last. Override
                          files should therefore be included.
        images          : Images the services depend on. These should be oci_load
                          targets (or aliases to them). The tarball output group is
                          used to get the docker-loadable tarball.
    """
    compose_binaries = ctx.toolchains["//tools/rules/docker_compose:docker_compose_toolchain_type"].info.docker_compose.files.to_list()
    compose_path = compose_binaries[0].short_path

    # docker_path = ctx.toolchains["@io_bazel_rules_docker//toolchains/docker:toolchain_type"].info.tool_path

    # Collect tarball files from oci_load targets via the "tarball" output group.
    # oci_load's default output is an mtree spec, not a tarball — the tarball is
    # in the "tarball" output group.
    image_files = []
    for target in ctx.attr.images:
        og = target[OutputGroupInfo] if OutputGroupInfo in target else None
        if og and "tarball" in og:
            image_files.extend(og["tarball"].to_list())
        else:
            # Fallback: use default outputs for non-oci_load targets
            image_files.extend(target.files.to_list())

    compose_files = ctx.files.compose_files

    args = []
    for compose_file in compose_files:
        args.append("-f")
        args.append(compose_file.short_path)

    image_file_paths = [image_file.short_path for image_file in image_files]

    executable = ctx.actions.declare_file(ctx.attr.name + ".sh")

    ctx.actions.expand_template(
        template = ctx.file._template,
        output = executable,
        substitutions = {
            "%{compose_args}": " ".join(args),
            "%{compose_binary}": compose_path,
            "%{image_files}": ",".join(image_file_paths),
            "%{command}": ctx.attr.command,
        },
        is_executable = True,
    )

    return [
        DefaultInfo(
            executable = executable,
            runfiles = ctx.runfiles(compose_binaries + compose_files + image_files),
        ),
    ]

_docker_compose_cmd = rule(
    implementation = _docker_compose_cmd_impl,
    attrs = {
        "compose_files": attr.label_list(
            allow_files = True,
            allow_empty = False,
            doc = "Compose files. This should include any overrides. Evaluated in order.",
        ),
        "images": attr.label_list(
            allow_empty = True,
            doc = "oci_load targets whose tarball output group is loaded into Docker.",
        ),
        "command": attr.string(
            default = "up",
            values = ["up", "down", "stop"],
            doc = "The command to run. Defaults to 'up'.",
        ),
        "_template": attr.label(
            allow_single_file = True,
            default = ":cmd.sh.tpl",
        ),
    },
    executable = True,
    toolchains = [
        "//tools/rules/docker_compose:docker_compose_toolchain_type",
    ],
)

def docker_compose(name, images = [], **kwargs):
    """
    Defines docker-compose up/down/stop targets.

    Args:
        name: Name for the target group.
        images: List of oci_load target labels (e.g. ["//path:my_image_load_docker"]).
                The tarball output group is used to load images into Docker.
        **kwargs: Passed to the underlying rule (e.g. compose_files).
    """
    _docker_compose_cmd(
        name = name + ".up",
        images = images,
        command = "up",
        **kwargs
    )

    _docker_compose_cmd(
        name = name + ".down",
        images = images,
        command = "down",
        **kwargs
    )

    _docker_compose_cmd(
        name = name + ".stop",
        images = images,
        command = "stop",
        **kwargs
    )
