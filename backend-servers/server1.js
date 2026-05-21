const { time } = require('console');
const http = require('http');


const sleep = (ms) => new Promise(
  resolve => setTimeout(resolve, ms)
);

const server = http.createServer(async (req, res) => {
    console.log('Request received on Server 1');
    await sleep(3000);
    res.writeHead(200, { 'Content-Type': 'text/plain' });
    res.end('Hello from Server 1\n');
});

server.listen(9001, () => {
    console.log('Server 1 is listening on port 9001');
});