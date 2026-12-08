"""Syncworking's private, line-oriented Blender adapter."""

import json
import math
import os
import sys

import bpy


def reply(index, log="", error=""):
    with open("reply.local.tmp", "w", encoding="utf-8") as stream:
        json.dump({"index": index, "log": log[:4096], "error": error[:512]}, stream, ensure_ascii=False)
    os.replace("reply.local.tmp", "reply.local.json")


def integer(value, lo, hi):
    if type(value) is not int or not lo <= value <= hi:
        raise ValueError(f"expected an integer between {lo} and {hi}")
    return value


def scene_object(name):
    if not isinstance(name, str) or name not in scene.objects:
        raise ValueError("the named object is absent from this scene")
    return scene.objects[name]


def inspect_scene():
    return json.dumps({
        "scene": scene.name, "frame": scene.frame_current,
        "samples": scene.cycles.samples, "device": device,
        "resolution": [scene.render.resolution_x, scene.render.resolution_y],
        "camera": scene.camera.name if scene.camera else None,
        "objects": [obj.name for obj in scene.objects[:32]],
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


def render():
    if scene.camera is None:
        raise ValueError("the scene has no active camera")
    scene.render.image_settings.file_format = "PNG"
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


def open_scene(device):
    bpy.ops.wm.open_mainfile(filepath=os.path.abspath("scene.blend"), load_ui=False, use_scripts=False)
    if bpy.data.libraries or any(
        getattr(data, "filepath", "") and not getattr(data, "packed_file", None)
        for collection in (bpy.data.images, bpy.data.sounds, bpy.data.fonts, bpy.data.movieclips, bpy.data.volumes)
        for data in collection
        if getattr(data, "source", "") not in ("GENERATED", "VIEWER") and getattr(data, "filepath", "") != "<builtin>"
    ):
        raise ValueError("pack external assets and make linked libraries local before opening the scene")
    s = bpy.context.scene
    s.render.engine = "CYCLES"
    if hasattr(s.render, "use_sequencer"):
        s.render.use_sequencer = False
    if hasattr(s.render, "use_compositing"):
        s.render.use_compositing = False
    if hasattr(s, "compositing_node_group"):
        s.compositing_node_group = None
    s.render.use_stamp = False
    s.render.filepath = os.path.abspath("preview.png")
    bpy.context.preferences.filepaths.save_version = 0
    if device == "CPU":
        s.cycles.device = "CPU"
    else:
        prefs = bpy.context.preferences.addons["cycles"].preferences
        prefs.compute_device_type = device
        prefs.refresh_devices()
        found = False
        for item in prefs.devices:
            item.use = item.type == device
            found = found or item.use
        if not found:
            raise ValueError(f"no {device} device is available to Cycles on this PC")
        s.cycles.device = "GPU"
    return s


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
