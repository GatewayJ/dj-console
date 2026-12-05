// Coordinates are shared by overview and field-level links.
export function layout(model, expanded) {
  const { tables, links, console: catalog } = model;
  const areas = [...new Set(tables.map((t) => t.area))];
  const column = expanded ? 274 : 194,
    card = expanded ? 247 : 163,
    header = 36;
  const width = column * areas.length + 10,
    boxWidth = column * 2 - 12;
  const nodes = [],
    byId = new Map();
  function add(table, x, y, w, fields) {
    const height = header + (fields ? table.fields.length * 19 + 6 : 0);
    const node = { table, x, y, w, height, fields };
    nodes.push(node);
    byId.set(table.id, node);
    return y + height;
  }
  const volumeY = add(catalog, 17, 39, boxWidth - 22, true) + 26;
  let bottom = volumeY + 68;
  areas.forEach((area, i) => {
    let y = volumeY + 68;
    for (const t of tables.filter((t) => t.area === area))
      y = add(t, 16 + i * column, y, card, expanded) + 20;
    bottom = Math.max(bottom, y);
  });
  function anchor(node, field) {
    return (
      node.y +
      (expanded
        ? header + 10 + 19 * node.table.fields.findIndex((f) => f[0] === field)
        : header / 2)
    );
  }
  const paths = links.map(([a, f, b, g, why], index) => {
    const p = byId.get(a),
      q = byId.get(b),
      same = p.x === q.x;
    const y1 = anchor(p, f),
      y2 = anchor(q, g),
      x1 = p.x + (q.x >= p.x ? card : 0),
      x2 = q.x + (same || p.x > q.x ? card : 0);
    const lane = 8 + (index % 5) * 3;
    let d;
    if (a === b && !expanded)
      d = `M${x1},${y1 - 6} C${x1 + 23},${y1 - 18} ${x1 + 23},${y1 + 18} ${x1},${y1 + 6}`;
    else if (same) d = `M${x1},${y1} H${x1 + lane} V${y2} H${x2}`;
    else if (Math.abs(p.x - q.x) === column) {
      const mid = (x1 + x2) / 2;
      d = `M${x1},${y1} C${mid},${y1} ${mid},${y2} ${x2},${y2}`;
    } else {
      const offset = Math.sign(q.x - p.x) * lane;
      d = `M${x1},${y1} H${x1 + offset} V${bottom + lane} H${x2 - offset} V${y2} H${x2}`;
    }
    return { a, b, d, label: `${a}.${f} → ${b}.${g} · ${why}` };
  });
  return {
    width,
    height: bottom + 26,
    volumeY,
    boxWidth,
    areas,
    column,
    nodes,
    paths,
  };
}
export function shorten(label, limit) {
  return label.length > limit ? label.slice(0, limit - 1) + "…" : label;
}
