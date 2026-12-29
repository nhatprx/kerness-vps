// Finding elements, and putting text into markup safely.

export const $ = selector => document.querySelector(selector);
export const $$ = selector => document.querySelectorAll(selector);

const ENTITIES = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
export const esc = text => String(text ?? '').replace(/[&<>"']/g, c => ENTITIES[c]);

const link = url => `<a href="${url}" target="_blank" rel="noopener noreferrer">${url}</a>`;
export const linkify = text => esc(text).replace(/https?:\/\/[^\s<>"']+/g, link);
