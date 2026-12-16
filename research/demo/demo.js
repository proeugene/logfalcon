(() => {
  'use strict';
  const byId = id => document.getElementById(id);
  const select = byId('scenario');
  const replay = byId('run');
  const download = byId('download');
  const progress = byId('progress');
  const count = value => value.toLocaleString('en-GB');
  let engine, animation, url;

  function element(tag, content, className) {
    const node = document.createElement(tag);
    node.textContent = content;
    if (className) node.className = className;
    return node;
  }

  const choices = Array.from(select.options, (option, index) => {
    const button = element('button', option.text);
    button.dataset.number = String(index + 1).padStart(2, '0');
    button.disabled = true;
    button.value = option.value;
    button.addEventListener('click', () => run(button.value));
    byId('choices').append(button);
    return button;
  });

  function recording(row, hasPrior) {
    const details = document.createElement('details');
    details.className = 'record';
    const summary = document.createElement('summary');
    const elapsed = row.spanUS >= 1000000 ? count(row.spanUS / 1000000) + ' s' : count(row.spanUS / 1000) + ' ms';
    const span = row.samples > 1 ? elapsed + ' observed' : 'Span unknown';
    let status = row.complete ? 'End found' : 'End missing';
    if (row.complete && hasPrior) status = row.matchesPrevious ? 'Seen before' : 'New in copy';
    if (row.duplicateOf) status = 'Duplicate';
    summary.append(
      element('strong', 'Recording ' + row.number),
      element('span', span, 'span'),
      element('span', status, row.complete ? 'ended' : 'warning')
    );
    const facts = [
      'Byte offset ' + count(row.start), count(row.bytes) + ' bytes',
      count(row.samples) + ' samples', row.reason
    ];
    if (row.matchesPrevious) facts.push('Matches recording ' + row.matchesPrevious + ' in the previous copy');
    if (row.duplicateOf) facts.push('Matches recording ' + row.duplicateOf + ' in this copy');
    details.append(summary, element('p', facts.join(' · '), 'evidence'));
    return details;
  }

  function showResults(result) {
    const incomplete = result.recordings.some(row => !row.complete);
    byId('transfer').dataset.tone = result.success ? 'done' : 'error';
    byId('state').textContent = result.success ? 'Copy complete' : result.decision;
    byId('message').classList.toggle('warning', incomplete || !result.success);
    byId('message').textContent = !result.success || incomplete ? result.explanation :
      result.previousBytes ? result.decision + ' · All source bytes were read.' :
      'Try “Added recording” to compare this dump with a longer one.';
    replay.querySelector('span').textContent = result.success ? 'Replay' : 'Retry copy';
    replay.disabled = false;
    if (!result.success) return;

    byId('recordings').replaceChildren(...result.recordings.map(row => recording(row, result.previousBytes > 0)));
    if (!incomplete && result.recordings.length && result.download?.length === result.bytes) {
      url = URL.createObjectURL(new Blob([result.download], {type: 'application/octet-stream'}));
      download.href = url;
      download.download = 'logfalcon-example-' + result.id + '.bbl';
      download.title = 'Download the full synthetic dump (' + count(result.bytes) + ' bytes)';
      download.hidden = false;
    }
    byId('comparison').textContent = result.previousBytes ?
      'Previous ' + count(result.previousBytes) + ' bytes · Current ' + count(result.bytes) + ' bytes' :
      'No previous copy';
    byId('explanation').textContent = incomplete ? 'This example starts with a single incomplete recording.' : result.explanation;
    byId('reuse').textContent = result.reusedBytes ?
      'With independent proof that the first ' + count(result.reusedBytes) + ' bytes were unchanged, the remaining read would be ' +
      count(result.readBytes - result.reusedBytes) + ' bytes, plus the proof. This example read all ' + count(result.readBytes) + ' bytes.' :
      'This example has no matching earlier data to reuse. A full read is needed.';
    byId('results').hidden = false;
  }

  function paint(bytes, total) {
    progress.max = total;
    progress.value = bytes;
    byId('bytes').textContent = count(bytes) + ' / ' + count(total) + ' bytes read';
    byId('percent').textContent = (bytes === total ? 100 : Math.min(99, Math.round(100 * bytes / total))) + '%';
  }

  function fail() {
    byId('transfer').dataset.tone = 'error';
    byId('state').textContent = 'Simulator unavailable';
    byId('message').textContent = 'Reload this page in a browser with WebAssembly enabled.';
    byId('bytes').textContent = 'No result';
    byId('percent').textContent = '';
    progress.value = 0;
    replay.disabled = true;
  }

  function run(id) {
    cancelAnimationFrame(animation);
    select.value = id;
    choices.forEach(button => button.setAttribute('aria-pressed', String(button.value === id)));
    byId('results').hidden = true;
    document.querySelector('.comparison details').open = false;
    download.hidden = true;
    download.removeAttribute('href');
    if (url) URL.revokeObjectURL(url);
    url = null;
    replay.disabled = true;
    replay.querySelector('span').textContent = 'Replay';
    byId('transfer').dataset.tone = 'busy';
    byId('state').textContent = 'Reading flash…';
    byId('message').classList.remove('warning');
    byId('message').textContent = 'Simulating a copy from the flight controller.';
    let result;
    try {
      result = engine.run(id);
    } catch {
      fail();
      return;
    }
    const start = performance.now();
    const reduced = matchMedia('(prefers-reduced-motion: reduce)').matches;
    function frame(now) {
      const fraction = reduced ? 1 : Math.min(1, Math.max(0, (now - start) / 1450));
      paint(Math.floor(result.readBytes * fraction), result.bytes);
      if (fraction < 1) animation = requestAnimationFrame(frame);
      else showResults(result);
    }
    frame(start);
  }

  select.addEventListener('change', () => run(select.value));
  replay.addEventListener('click', () => run(select.value === 'interrupted' ? 'copy' : select.value));
  Promise.resolve(window.logfalconReady).then(api => {
    if (!api) throw new Error('Missing simulator');
    engine = api;
    select.disabled = false;
    choices.forEach(button => button.disabled = false);
    run('copy');
  }).catch(fail);
})();
