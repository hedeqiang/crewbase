import * as T from "three";
import { RoundedBoxGeometry } from "three/examples/jsm/geometries/RoundedBoxGeometry.js";

export const ink = "#263439", milk = "#fffaf1", oak = "#844629", lightOak = "#bf8051", gold = "#dcaa62", leaf = "#24735a";
export const pi = Math.PI;

export function group(parent: T.Object3D, x = 0, y = 0, z = 0, angle = 0) {
  const g = new T.Group();
  g.position.set(x, y, z);
  g.rotation.y = angle;
  parent.add(g);
  return g;
}

// Geometry and materials belong to a single mounted office, including its visitors.
export class Models {
  private shapes = new Map<string, T.BufferGeometry>();
  private paints = new Map<string, T.Material>();
  private instances: T.InstancedMesh[] = [];
  private textures: T.Texture[] = [];

  private shape(key: string, make: () => T.BufferGeometry) {
    if (!this.shapes.has(key)) this.shapes.set(key, make());
    return this.shapes.get(key)!;
  }

  private paint(color: string) {
    if (!this.paints.has(color)) {
      const material = new T.MeshStandardMaterial({ color, roughness: .76 });
      if (color === "#e5ffff") material.emissive.set("#97d9e1");
      this.paints.set(color, material);
    }
    return this.paints.get(color)!;
  }

  private add(parent: T.Object3D, shape: T.BufferGeometry, paint: string | T.Material, x: number, y: number, z: number) {
    const mesh = new T.Mesh(shape, typeof paint === "string" ? this.paint(paint) : paint);
    mesh.position.set(x, y, z);
    mesh.castShadow = mesh.receiveShadow = mesh.material instanceof T.MeshStandardMaterial;
    parent.add(mesh);
    return mesh;
  }

  box(parent: T.Object3D, color: string, x: number, y: number, z: number, w: number, h: number, d: number, radius = 0) {
    const segments = radius < .13 ? 1 : 3;
    const shape = radius ? this.shape([w, h, d, radius].join(), () => new RoundedBoxGeometry(w, h, d, segments, radius))
      : this.shape("cube", () => new T.BoxGeometry());
    const mesh = this.add(parent, shape, color, x, y, z);
    if (!radius) mesh.scale.set(w, h, d);
    return mesh;
  }

  ball(parent: T.Object3D, color: string, x: number, y: number, z: number, rx: number, ry = rx, rz = rx) {
    const shape = this.shape("sphere", () => new T.SphereGeometry(1, 16, 12));
    const mesh = this.add(parent, shape, color, x, y, z);
    mesh.scale.set(rx, ry, rz);
    return mesh;
  }

  tube(parent: T.Object3D, color: string, x: number, y: number, z: number, r: number, h: number, base = r) {
    const ratio = base / r;
    const shape = this.shape("tube" + ratio, () => new T.CylinderGeometry(1, ratio, 1, 32));
    const mesh = this.add(parent, shape, color, x, y, z);
    mesh.scale.set(r, h, r);
    return mesh;
  }

  ring(parent: T.Object3D, color: string, x: number, y: number, z: number, r: number, thickness: number) {
    const shape = this.shape("ring" + r + "," + thickness,
      () => new T.TorusGeometry(r, thickness, 10, 40));
    return this.add(parent, shape, color, x, y, z);
  }

  // Original artwork for signs, screens, window views and contact shadows.
  art(parent: T.Object3D, key: string, x: number, y: number, z: number, w: number, h: number,
      draw: (ctx: CanvasRenderingContext2D, width: number, height: number) => void) {
    if (!this.paints.has(key)) {
      const canvas = document.createElement("canvas");
      const wide = (key.startsWith("sky") && w > h) || key === "stone";
      canvas.width = key.startsWith("shade") ? 128 : wide ? 2048 : 768;
      canvas.height = Math.round(canvas.width * h / w);
      draw(canvas.getContext("2d")!, canvas.width, canvas.height);
      const map = new T.CanvasTexture(canvas);
      map.colorSpace = T.SRGBColorSpace;
      map.anisotropy = 4;
      this.textures.push(map);
      this.paints.set(key, new T.MeshBasicMaterial({ map, transparent: true, depthWrite: false }));
    }
    const mesh = this.add(parent, this.shape("sheet", () => new T.PlaneGeometry()), this.paints.get(key)!, x, y, z);
    mesh.scale.set(w, h, 1);
    return mesh;
  }

  surface(mesh: T.Mesh<T.BufferGeometry, T.Material>) {
    const material = new T.MeshStandardMaterial({ map: (mesh.material as T.MeshBasicMaterial).map, roughness: .84 });
    this.paints.set("floor", material);
    mesh.material = material;
    mesh.receiveShadow = true;
  }

  shade(parent: T.Object3D, x: number, z: number, w: number, d: number, y = .012, strength = .28) {
    const mesh = this.art(parent, "shade" + strength, x, y, z, w, w, (ctx, size) => {
      const g = ctx.createRadialGradient(64, 64, 0, 64, 64, 64);
      g.addColorStop(0, "rgba(37,31,28," + strength + ")");
      g.addColorStop(.5, "rgba(37,31,28," + strength * .68 + ")");
      g.addColorStop(1, "rgba(37,31,28,0)");
      ctx.fillStyle = g;
      ctx.fillRect(0, 0, size, size);
    });
    mesh.scale.y = d;
    mesh.rotation.x = -pi / 2;
    return mesh;
  }

  // Batch fixed furniture by shape; a whole row of books costs one draw call.
  batch(room: T.Group) {
    room.updateMatrixWorld();
    const batches = new Map<T.BufferGeometry, T.Mesh<T.BufferGeometry, T.MeshStandardMaterial>[]>();
    room.traverse((obj) => {
      if (!(obj instanceof T.Mesh) || !(obj.material instanceof T.MeshStandardMaterial) || obj.material.map) return;
      if (!batches.has(obj.geometry)) batches.set(obj.geometry, []);
      batches.get(obj.geometry)!.push(obj);
    });
    for (const [shape, objects] of batches) {
      if (objects.length < 2) continue;
      const batch = new T.InstancedMesh(shape, this.paint("#ffffff"), objects.length);
      batch.castShadow = batch.receiveShadow = true;
      objects.forEach((object, i) => {
        batch.setMatrixAt(i, object.matrixWorld);
        batch.setColorAt(i, object.material.color);
        object.removeFromParent();
      });
      this.instances.push(batch);
      room.add(batch);
    }
  }

  dispose() {
    for (const item of [...this.instances, ...this.textures, ...this.paints.values(), ...this.shapes.values()]) item.dispose();
  }
}
