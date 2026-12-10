// The bundle embeds all bytes. The demo accepts only built-in scenario names.
window.logfalconReady = new Promise((resolve, reject) => {
  const go = new Go();
  const encoded = document.getElementById('logfalcon-wasm').textContent.trim();
  const raw = atob(encoded);
  const bytes = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i);
  window.logfalconRegister = function (invoke) {
    delete window.logfalconRegister;
    resolve({
      run(id) {
        const result = invoke(id);
        if (!result) throw new Error('Unable to run that example.');
        return result;
      }
    });
  };
  new Response(new Blob([bytes]).stream().pipeThrough(new DecompressionStream("gzip"))).arrayBuffer()
    .then(engine => WebAssembly.instantiate(engine, go.importObject))
    .then(({ instance }) => go.run(instance))
    .catch(reject);
});
