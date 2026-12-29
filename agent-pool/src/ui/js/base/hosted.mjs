// VPS Control: whether this page is shown by a server instead of the computer in front of you. src/server/ui-files.mjs
// says so on <html>; css/hosted.css hides what does not apply.

export const HOSTED = document.documentElement?.dataset.hosted !== undefined;
