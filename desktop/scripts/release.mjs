try {
  const module = process.platform === "darwin" ? "./release-macos.mjs"
    : process.platform === "win32" ? "./release-windows.mjs" : null;
  if (!module) throw new Error("Desktop releases require an Apple Silicon Mac or Windows x64.");
  const { main } = await import(module);
  main();
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
