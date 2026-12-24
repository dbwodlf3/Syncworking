"""Syncworking's private, line-oriented Blender adapter."""

import contextlib
import json
import math
import os
import sys

import bpy


def reply(index, log="", error=""):
    # Each command has its own file. The receiver reads it once the JSON is whole.
    with open(f"reply.{index}.local.json", "w", encoding="utf-8") as stream:
        json.dump({"log": log[:4096], "error": error[:512]}, stream, ensure_ascii=False)


def integer(value, lo, hi):
    if type(value) is not int or not lo <= value <= hi:
        raise ValueError(f"expected an integer between {lo} and {hi}")
    return value


def scene_object(name):
    if not isinstance(name, str) or name not in scene.objects:
        raise ValueError("the named object is absent from this scene")
    return scene.objects[name]


def listed(key, objects, room):
    """Name the objects that fit, and count the others."""
    names = []
    for obj in objects:
        room -= len(json.dumps(obj.name, ensure_ascii=False).encode()) + 2
        if room < 0:
            return {key: names, key + "_not_listed": len(objects) - len(names)}
        names.append(obj.name)
    return {key: names}


def inspect_scene():
    # The receiver passes on up to 4000 bytes for a step.
    return json.dumps({
        "scene": scene.name, "frame": scene.frame_current,
        "samples": scene.cycles.samples, "device": device,
        "resolution": [scene.render.resolution_x, scene.render.resolution_y],
        "camera": scene.camera.name if scene.camera else None,
        **listed("cameras", [obj for obj in scene.objects if obj.type == "CAMERA"], 1000),
        **listed("objects", scene.objects, 2000),
    }, ensure_ascii=False)


def samples(count):
    scene.cycles.samples = integer(count, 1, 65536)


def resolution(width, height):
    w, h = integer(width, 4, 16384), integer(height, 4, 16384)
    if w * h > 64 * 1024 * 1024:
        raise ValueError("resolution exceeds 64 megapixels")
    scene.render.resolution_x, scene.render.resolution_y = w, h
    scene.render.resolution_percentage = 100


def frame(number):
    scene.frame_set(integer(number, -1048574, 1048574))


def camera(name):
    obj = scene_object(name)
    if obj.type != "CAMERA":
        raise ValueError("the named object is not a camera")
    scene.camera = obj


def move(name, x, y, z):
    obj = scene_object(name)
    if not all(type(v) in (float, int) and math.isfinite(v) and abs(v) <= 1e7 for v in (x, y, z)):
        raise ValueError("coordinates must be finite numbers within 10000000 units")
    obj.location = (x, y, z)


@contextlib.contextmanager
def preview_settings():
    """Change the scene for a preview only. export_scene returns it as it was."""
    render, image = scene.render, scene.render.image_settings
    settings = [
        (render, "engine", "CYCLES"),
        (render, "use_sequencer", False),
        (render, "use_compositing", False),
        (render, "use_freestyle", False),
        (scene, "compositing_node_group", None),
        (render, "use_stamp", False),
        (render, "use_multiview", False),
        (scene.cycles, "device", "CPU" if device == "CPU" else "GPU"),
        (scene.cycles, "shading_system", False),  # Open Shading Language
        (image, "media_type", "IMAGE"),
        (image, "file_format", "PNG"),
    ]
    # Older and newer versions of Blender lack some of them. The file format
    # limits the color settings, so they are restored after it.
    settings = [setting for setting in settings if hasattr(setting[0], setting[1])]
    names = [setting[:2] for setting in settings] + [(image, "color_mode"), (image, "color_depth")]
    before = [(owner, name, getattr(owner, name)) for owner, name in names]
    try:
        for owner, name, value in settings:
            setattr(owner, name, value)
        yield
    finally:
        for owner, name, value in before:
            setattr(owner, name, value)


def render():
    if scene.camera is None:
        raise ValueError("the scene has no active camera")
    with preview_settings():
        if "FINISHED" not in bpy.ops.render.render(write_still=False):
            raise ValueError("Blender cancelled the render")
        bpy.data.images["Render Result"].save_render(os.path.abspath("preview.png"), scene=scene)
    return "preview.png"


def export_scene():
    if "FINISHED" not in bpy.ops.wm.save_as_mainfile(filepath=os.path.abspath("edited.blend"), copy=True):
        raise ValueError("Blender could not save the scene copy")
    return "edited.blend"


commands = {
    "inspect": inspect_scene, "samples": samples, "resolution": resolution,
    "frame": frame, "camera": camera, "move": move, "render": render,
    "export_scene": export_scene,
}


def needs_other_files():
    files = [data for collection in (bpy.data.images, bpy.data.sounds, bpy.data.fonts, bpy.data.movieclips, bpy.data.volumes)
             for data in collection
             if getattr(data, "source", "") not in ("GENERATED", "VIEWER") and data.filepath not in ("", "<builtin>")]
    # Blender 5 also lists the libraries that packed data came from.
    linked = [data for library in bpy.data.libraries for data in library.users_id]
    trees = [owner.node_tree for owners in (bpy.data.materials, bpy.data.worlds, bpy.data.lights) for owner in owners]
    nodes = [node for tree in [*bpy.data.node_groups, *trees] if tree for node in tree.nodes]
    return (
        len(bpy.data.cache_files) > 0
        or any(not getattr(data, "packed_file", None) for data in files)
        or any(not getattr(data, "is_linked_packed", False) for data in linked)
        or any(node.bl_idname.startswith("GeometryNodeImport") for node in nodes)
        or any(node.bl_idname in ("ShaderNodeTexIES", "ShaderNodeScript") and node.mode == "EXTERNAL" for node in nodes)
    )


def open_scene(device):
    bpy.ops.wm.open_mainfile(filepath=os.path.abspath("scene.blend"), load_ui=False, use_scripts=False)
    if needs_other_files():
        raise ValueError("pack external assets and make linked libraries local before opening the scene")
    bpy.context.preferences.filepaths.save_version = 0
    if device != "CPU":
        prefs = bpy.context.preferences.addons["cycles"].preferences
        prefs.compute_device_type = device
        prefs.refresh_devices()
        found = False
        for item in prefs.devices:
            item.use = item.type == device
            found = found or item.use
        if not found:
            raise ValueError(f"no {device} device is available to Cycles on this PC")
    return bpy.context.scene


device = sys.argv[-1]
try:
    scene = open_scene(device)
    reply(0, inspect_scene())
except ValueError as exc:
    reply(0, error=str(exc))
    raise
except Exception:
    reply(0, error="Blender could not open the scene or initialize the configured Cycles device")
    raise

for index, line in enumerate(sys.stdin.buffer, 1):
    try:
        call = json.loads(line)
        result = commands[call["verb"]](*call["args"])
        reply(index, result or "ok")
    except (KeyError, ValueError, TypeError) as exc:
        reply(index, error=str(exc))
    except Exception as exc:
        reply(index, error=f"Blender could not complete the command ({type(exc).__name__})")
