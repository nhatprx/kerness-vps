// Packs an extension the way editors install one: a .vsix, which is a zip file. Nothing in it is compressed.

import { crc32 } from 'node:zlib';

const DATE = 0x21;      // 1 January 1980, the earliest a zip file knows, so the same files always give the same package

function record(signature, fields) {
  const out = Buffer.alloc(4 + fields.reduce((sum, [size]) => sum + size, 0));
  let at = out.writeUInt32LE(signature);
  for (const [size, value] of fields) at = out.writeUIntLE(value, at, size);
  return out;
}
/** @param files { name: text } @returns Buffer */
export function zip(files) {
  const parts = [], directory = [];
  let at = 0;
  for (const [path, text] of Object.entries(files)) {
    const name = Buffer.from(path), data = Buffer.from(text);
    const sizes = [[4, data.length], [4, data.length], [2, name.length], [2, 0]];
    const common = [[2, 20], [2, 0x800], [2, 0], [2, 0], [2, DATE], [4, crc32(data)], ...sizes];
    const local = Buffer.concat([record(0x04034b50, common), name, data]);
    directory.push(record(0x02014b50, [[2, 20], ...common, [2, 0], [2, 0], [2, 0], [4, 0], [4, at]]), name);
    parts.push(local);
    at += local.length;
  }
  const list = Buffer.concat(directory), n = Object.keys(files).length;
  return Buffer.concat([...parts, list, record(0x06054b50, [[2, 0], [2, 0], [2, n], [2, n], [4, list.length], [4, at], [2, 0]])]);
}

const TYPES = `<?xml version="1.0" encoding="utf-8"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension=".json" ContentType="application/json"/><Default Extension=".js" ContentType="application/javascript"/>
<Default Extension=".vsixmanifest" ContentType="text/xml"/></Types>`;
const manifest = p => `<?xml version="1.0" encoding="utf-8"?>
<PackageManifest Version="2.0.0" xmlns="http://schemas.microsoft.com/developer/vsx-schema/2011">
<Metadata><Identity Language="en-US" Id="${p.name}" Version="${p.version}" Publisher="${p.publisher}"/>
<DisplayName>${p.displayName}</DisplayName><Description>${p.description}</Description></Metadata>
<Installation><InstallationTarget Id="Microsoft.VisualStudio.Code"/></Installation><Dependencies/>
<Assets><Asset Type="Microsoft.VisualStudio.Code.Manifest" Path="extension/package.json" Addressable="true"/></Assets>
</PackageManifest>`;

/** @param packageJson its package.json, whose texts hold nothing XML would read @param programs { name: text } of its .js files */
export const vsix = (packageJson, programs) => zip({
  '[Content_Types].xml': TYPES, 'extension.vsixmanifest': manifest(JSON.parse(packageJson)), 'extension/package.json': packageJson,
  ...Object.fromEntries(Object.entries(programs).map(([name, text]) => [`extension/${name}`, text])),
});
