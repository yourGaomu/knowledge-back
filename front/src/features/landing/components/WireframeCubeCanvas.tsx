import { useEffect, useRef, useState } from 'react';

type Vec3 = [number, number, number];

const OUTER_VERTICES: Vec3[] = [
  [-1, -1, -1],
  [1, -1, -1],
  [1, 1, -1],
  [-1, 1, -1],
  [-1, -1, 1],
  [1, -1, 1],
  [1, 1, 1],
  [-1, 1, 1],
];

const EDGES: Array<[number, number]> = [
  [0, 1],
  [1, 2],
  [2, 3],
  [3, 0],
  [4, 5],
  [5, 6],
  [6, 7],
  [7, 4],
  [0, 4],
  [1, 5],
  [2, 6],
  [3, 7],
];

function rotatePoint([x, y, z]: Vec3, rx: number, ry: number): Vec3 {
  const cosY = Math.cos(ry);
  const sinY = Math.sin(ry);
  const x1 = x * cosY - z * sinY;
  const z1 = x * sinY + z * cosY;

  const cosX = Math.cos(rx);
  const sinX = Math.sin(rx);
  const y2 = y * cosX - z1 * sinX;
  const z2 = y * sinX + z1 * cosX;

  return [x1, y2, z2];
}

export function WireframeCubeCanvas({ size = 240 }: { size?: number }) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const rotRef = useRef({ rx: 0.55, ry: 0.72, vx: 0.004, vy: 0.008 });
  const dragRef = useRef<{ active: boolean; x: number; y: number }>({
    active: false,
    x: 0,
    y: 0,
  });
  const [grabbing, setGrabbing] = useState(false);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    let ctx: CanvasRenderingContext2D | null = null;
    try {
      ctx = canvas.getContext('2d');
    } catch {
      ctx = null;
    }
    if (!ctx) return;

    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    canvas.width = size * dpr;
    canvas.height = size * dpr;
    ctx.scale(dpr, dpr);

    const reducedMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    let rafId = 0;

    const draw = () => {
      if (!ctx) return;
      ctx.clearRect(0, 0, size, size);

      if (!dragRef.current.active && !reducedMotion) {
        rotRef.current.rx += rotRef.current.vx;
        rotRef.current.ry += rotRef.current.vy;
      }

      const { rx, ry } = rotRef.current;
      const project = (v: Vec3, scaleFactor: number): [number, number] => {
        const [px, py, pz] = rotatePoint(v, rx, ry);
        const perspective = 3.4 / (3.4 + pz * 0.65);
        return [
          size / 2 + px * scaleFactor * perspective,
          size / 2 + py * scaleFactor * perspective,
        ];
      };

      const outerScale = size * 0.25;
      const innerScale = size * 0.135;
      const outerPts = OUTER_VERTICES.map((v) => project(v, outerScale));
      const innerPts = OUTER_VERTICES.map((v) => project(v, innerScale));

      // Connect outer to inner corners for tesseract/system-cube depth
      ctx.strokeStyle = 'rgba(243, 134, 161, 0.45)';
      ctx.lineWidth = 1;
      for (let i = 0; i < 8; i++) {
        const a = outerPts[i];
        const b = innerPts[i];
        if (!a || !b) continue;
        ctx.beginPath();
        ctx.moveTo(a[0], a[1]);
        ctx.lineTo(b[0], b[1]);
        ctx.stroke();
      }

      // Inner pink cube
      ctx.strokeStyle = '#f386a1';
      ctx.lineWidth = 1.6;
      for (const [i, j] of EDGES) {
        const a = innerPts[i];
        const b = innerPts[j];
        if (!a || !b) continue;
        ctx.beginPath();
        ctx.moveTo(a[0], a[1]);
        ctx.lineTo(b[0], b[1]);
        ctx.stroke();
      }

      // Outer crisp white wireframe cube
      ctx.strokeStyle = '#fefefe';
      ctx.lineWidth = 2;
      for (const [i, j] of EDGES) {
        const a = outerPts[i];
        const b = outerPts[j];
        if (!a || !b) continue;
        ctx.beginPath();
        ctx.moveTo(a[0], a[1]);
        ctx.lineTo(b[0], b[1]);
        ctx.stroke();
      }

      if (!reducedMotion) {
        rafId = window.requestAnimationFrame(draw);
      }
    };

    draw();
    return () => window.cancelAnimationFrame(rafId);
  }, [size]);

  return (
    <canvas
      ref={canvasRef}
      width={size}
      height={size}
      aria-label="可拖拽旋转的三维系统立方体"
      style={{
        width: size,
        height: size,
        cursor: grabbing ? 'grabbing' : 'grab',
        touchAction: 'none',
        display: 'block',
      }}
      onPointerDown={(e) => {
        dragRef.current = { active: true, x: e.clientX, y: e.clientY };
        setGrabbing(true);
        e.currentTarget.setPointerCapture(e.pointerId);
      }}
      onPointerMove={(e) => {
        if (!dragRef.current.active) return;
        const dx = e.clientX - dragRef.current.x;
        const dy = e.clientY - dragRef.current.y;
        dragRef.current.x = e.clientX;
        dragRef.current.y = e.clientY;
        rotRef.current.ry += dx * 0.012;
        rotRef.current.rx += dy * 0.012;
      }}
      onPointerUp={(e) => {
        dragRef.current.active = false;
        setGrabbing(false);
        e.currentTarget.releasePointerCapture(e.pointerId);
      }}
      onPointerCancel={() => {
        dragRef.current.active = false;
        setGrabbing(false);
      }}
    />
  );
}
