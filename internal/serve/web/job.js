// Live progress for a job page: the log and the stage, over server-sent
// events. The page reloads once the job is finished, to show its results.
(function () {
  "use strict";
  var status = document.getElementById("status");
  var order = ["analyze", "build", "export", "verify"];
  function stages(job) {
    var at = order.indexOf(job.stage);
    document.querySelectorAll("#stages li").forEach(function (li) {
      var i = order.indexOf(li.dataset.stage);
      var c = "";
      if (i < at || (job.state === "done" && i <= at)) c = "past";
      else if (i === at) c = job.state === "running" ? "current" : (job.state === "done" ? "past" : "stopped");
      li.className = c;
    });
  }
  stages({ state: document.getElementById("state").textContent, stage: status.dataset.stage });
  if (!status || status.dataset.live !== "true" || !window.EventSource) return;
  var log = document.getElementById("log");
  var state = document.getElementById("state");
  var es = new EventSource("/jobs/" + status.dataset.job + "/events");
  es.addEventListener("log", function (e) {
    var follow = window.innerHeight + window.scrollY >= document.body.scrollHeight - 40;
    log.appendChild(document.createTextNode(e.data + "\n"));
    if (follow) window.scrollTo(0, document.body.scrollHeight);
  });
  es.addEventListener("state", function (e) {
    var job = JSON.parse(e.data);
    state.textContent = job.state + (job.state === "running" ? " · " + job.stage : "");
    state.className = "state " + job.state;
    stages(job);
  });
  es.addEventListener("end", function () {
    es.close();
    window.location.reload();
  });
})();
